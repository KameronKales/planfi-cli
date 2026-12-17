package planning_test

import (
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

const (
	checkDocSHA1 = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	checkDocSHA2 = "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"
)

func openCheckDocsTestHousehold(t *testing.T, backend string) (*planning.Household, household.Store, string) {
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
		return h, st, ""
	case "sqlite":
		requireSQLite(t)
		path := filepath.Join(t.TempDir(), "check-documents.sqlite")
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
		return h, st, path
	default:
		t.Fatalf("unknown backend %q", backend)
		return nil, nil, ""
	}
}

func assertCheckDocsInvalidPointer(t *testing.T, err error, wantPtr string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected invalid_input error at %q, got nil", wantPtr)
	}
	if !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput, got %v", err)
	}
	gotPtr, ok := planning.InputPointer(err)
	if !ok || gotPtr != wantPtr {
		t.Fatalf("error JSON Pointer = (%q, %v), want (%q, true); err=%v", gotPtr, ok, wantPtr, err)
	}
}

func seedCheckDocsProperty(t *testing.T, h *planning.Household, id string) {
	t.Helper()
	if _, err := h.SaveRealEstateProperty(t.Context(), planning.SaveRealEstatePropertyRequest{
		Property: planning.RealEstateProperty{
			ID:                        id,
			Name:                      "Property " + id,
			Kind:                      "primary_residence",
			Owner:                     "Ren Example",
			PurchaseDate:              "2020-05-01",
			PurchasePrice:             planning.USDFromCents(45000000),
			PrimaryResidenceStartDate: "2020-05-01",
			PrimaryResidenceEndDate:   "2026-05-01",
		},
	}); err != nil {
		t.Fatalf("SaveRealEstateProperty(%s): %v", id, err)
	}
}

func seedCheckDocsEntity(t *testing.T, h *planning.Household, id string, kind planning.HouseholdEntityKind, displayName string) {
	t.Helper()
	if _, err := h.SaveHouseholdEntity(t.Context(), planning.SaveHouseholdEntityRequest{
		EffectiveAt: "2025-01-01",
		Payload: planning.HouseholdEntity{
			ID:          id,
			Kind:        kind,
			DisplayName: displayName,
		},
	}); err != nil {
		t.Fatalf("SaveHouseholdEntity(%s): %v", id, err)
	}
}

func seedCheckDocsAccount(t *testing.T, h *planning.Household, id string) {
	t.Helper()
	if _, err := h.SaveInvestmentAccount(t.Context(), planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID:          id,
			Name:        "Account " + id,
			Owners:      []string{"Ren"},
			Institution: "Example Brokerage",
			Kind:        "traditional-ira",
			AsOf:        "2026-05-01",
			Balance:     planning.KnownBalance(planning.USDFromCents(10000000)),
		},
	}); err != nil {
		t.Fatalf("SaveInvestmentAccount(%s): %v", id, err)
	}
}

func seedCheckDocsGrant(t *testing.T, h *planning.Household, id string) {
	t.Helper()
	shares100, err := planning.ParseShareQuantity("100")
	if err != nil {
		t.Fatalf("ParseShareQuantity: %v", err)
	}
	if _, err := h.SaveEquityGrant(t.Context(), planning.SaveEquityGrantRequest{
		Grant: planning.EquityGrant{
			ID:          id,
			Kind:        "rsu",
			Symbol:      "EXMP",
			Owner:       "Ren Example",
			GrantDate:   "2025-01-15",
			TotalShares: shares100,
			VestingSchedule: []planning.EquityVestTranche{
				{ID: "t1", VestDate: "2026-01-15", Shares: shares100},
			},
		},
	}); err != nil {
		t.Fatalf("SaveEquityGrant(%s): %v", id, err)
	}
}

func saveTestDoc(t *testing.T, h *planning.Household, effectiveAt string, expectedRev planning.Revision, doc planning.DocumentRef) planning.VersionedEnvelope[planning.DocumentRef] {
	t.Helper()
	env, err := h.SaveDocumentRef(t.Context(), planning.SaveDocumentRefRequest{
		EffectiveAt:      effectiveAt,
		ExpectedRevision: expectedRev,
		Payload:          doc,
	})
	if err != nil {
		t.Fatalf("SaveDocumentRef(%s): %v", doc.ID, err)
	}
	return env
}

func TestCheckDocumentsRequestValidationErrors(t *testing.T) {
	h, _, _ := openCheckDocsTestHousehold(t, "memory")
	ctx := t.Context()

	// Invalid asOf dates.
	for _, badDate := range []string{"", "2026-02-30", "2026/06/30", "2026-06-30T00:00:00Z", "not-a-date"} {
		_, err := h.CheckDocuments(ctx, planning.CheckDocumentsRequest{
			AsOf: badDate,
			Requirements: []planning.CheckDocumentRequirement{
				{Kind: planning.DocumentKindPolicyDec, LinkedRef: "policy:home"},
			},
		})
		assertCheckDocsInvalidPointer(t, err, "/asOf")
	}

	// Empty checklist (nil and empty slice).
	_, err := h.CheckDocuments(ctx, planning.CheckDocumentsRequest{AsOf: "2026-06-30"})
	assertCheckDocsInvalidPointer(t, err, "/requirements")

	_, err = h.CheckDocuments(ctx, planning.CheckDocumentsRequest{
		AsOf:         "2026-06-30",
		Requirements: []planning.CheckDocumentRequirement{},
	})
	assertCheckDocsInvalidPointer(t, err, "/requirements")

	// 101 requirements exceeds cap of 100.
	overCap := make([]planning.CheckDocumentRequirement, 101)
	for i := range overCap {
		overCap[i] = planning.CheckDocumentRequirement{
			Kind:      planning.DocumentKindPolicyDec,
			LinkedRef: planning.AssetRef(fmt.Sprintf("policy:p-%03d", i)),
		}
	}
	_, err = h.CheckDocuments(ctx, planning.CheckDocumentsRequest{
		AsOf:         "2026-06-30",
		Requirements: overCap,
	})
	assertCheckDocsInvalidPointer(t, err, "/requirements")

	// Exactly 100 unique requirements is valid and preserves exact input order.
	exactCap := overCap[:100]
	res100, err := h.CheckDocuments(ctx, planning.CheckDocumentsRequest{
		AsOf:         "2026-06-30",
		Requirements: exactCap,
	})
	if err != nil {
		t.Fatalf("100 unique requirements should succeed: %v", err)
	}
	if res100.Complete || len(res100.Checks) != 100 {
		t.Fatalf("expected Complete=false and 100 checks, got Complete=%v len=%d", res100.Complete, len(res100.Checks))
	}
	for i, row := range res100.Checks {
		if row.Requirement != exactCap[i] || row.Status != planning.CheckDocumentStatusMissing || row.DocumentIDs == nil || len(row.DocumentIDs) != 0 {
			t.Fatalf("row %d mismatch: %+v", i, row)
		}
	}

	// Unsupported checklist kinds (w2, paystub, statement, capital_improvement, unknown, blank).
	for _, badKind := range []planning.DocumentKind{
		planning.DocumentKindW2,
		planning.DocumentKindPaystub,
		planning.DocumentKindStatement,
		planning.DocumentKindCapitalImprovement,
		planning.DocumentKind("unknown"),
		planning.DocumentKind(""),
	} {
		_, err := h.CheckDocuments(ctx, planning.CheckDocumentsRequest{
			AsOf: "2026-06-30",
			Requirements: []planning.CheckDocumentRequirement{
				{Kind: badKind, LinkedRef: "policy:home"},
			},
		})
		assertCheckDocsInvalidPointer(t, err, "/requirements/0/kind")
	}

	// Missing or invalid poaType on poa, and disallowed poaType on non-poa.
	_, err = h.CheckDocuments(ctx, planning.CheckDocumentsRequest{
		AsOf: "2026-06-30",
		Requirements: []planning.CheckDocumentRequirement{
			{Kind: planning.DocumentKindPOA, LinkedRef: "entity:ren"},
		},
	})
	assertCheckDocsInvalidPointer(t, err, "/requirements/0/poaType")

	_, err = h.CheckDocuments(ctx, planning.CheckDocumentsRequest{
		AsOf: "2026-06-30",
		Requirements: []planning.CheckDocumentRequirement{
			{Kind: planning.DocumentKindPOA, LinkedRef: "entity:ren", POAType: planning.POAType("durable")},
		},
	})
	assertCheckDocsInvalidPointer(t, err, "/requirements/0/poaType")

	_, err = h.CheckDocuments(ctx, planning.CheckDocumentsRequest{
		AsOf: "2026-06-30",
		Requirements: []planning.CheckDocumentRequirement{
			{Kind: planning.DocumentKindDeed, LinkedRef: "property:home", POAType: planning.POATypeFinancial},
		},
	})
	assertCheckDocsInvalidPointer(t, err, "/requirements/0/poaType")

	// Missing or non-4-digit taxYear on 1040, and disallowed taxYear on non-1040.
	for _, badYear := range []int{0, -2025, 999, 10000} {
		_, err = h.CheckDocuments(ctx, planning.CheckDocumentsRequest{
			AsOf: "2026-06-30",
			Requirements: []planning.CheckDocumentRequirement{
				{Kind: planning.DocumentKind1040, LinkedRef: "entity:ren", TaxYear: badYear},
			},
		})
		assertCheckDocsInvalidPointer(t, err, "/requirements/0/taxYear")
	}

	_, err = h.CheckDocuments(ctx, planning.CheckDocumentsRequest{
		AsOf: "2026-06-30",
		Requirements: []planning.CheckDocumentRequirement{
			{Kind: planning.DocumentKindWill, LinkedRef: "entity:ren", TaxYear: 2025},
		},
	})
	assertCheckDocsInvalidPointer(t, err, "/requirements/0/taxYear")

	// Malformed linkedRefs.
	for _, badRef := range []planning.AssetRef{"", "home", "unknown:home", "property:has space", "property:a:b", "property:%2a"} {
		_, err = h.CheckDocuments(ctx, planning.CheckDocumentsRequest{
			AsOf: "2026-06-30",
			Requirements: []planning.CheckDocumentRequirement{
				{Kind: planning.DocumentKindDeed, LinkedRef: badRef},
			},
		})
		assertCheckDocsInvalidPointer(t, err, "/requirements/0/linkedRef")
	}

	// Duplicate expectations.
	_, err = h.CheckDocuments(ctx, planning.CheckDocumentsRequest{
		AsOf: "2026-06-30",
		Requirements: []planning.CheckDocumentRequirement{
			{Kind: planning.DocumentKindPolicyDec, LinkedRef: "policy:home"},
			{Kind: planning.DocumentKindPolicyDec, LinkedRef: "policy:home"},
		},
	})
	assertCheckDocsInvalidPointer(t, err, "/requirements/1")

	_, err = h.CheckDocuments(ctx, planning.CheckDocumentsRequest{
		AsOf: "2026-06-30",
		Requirements: []planning.CheckDocumentRequirement{
			{Kind: planning.DocumentKindPOA, LinkedRef: "entity:ren", POAType: planning.POATypeFinancial},
			{Kind: planning.DocumentKindPOA, LinkedRef: "entity:ren", POAType: planning.POATypeMedical},
			{Kind: planning.DocumentKindPOA, LinkedRef: "entity:ren", POAType: planning.POATypeFinancial},
		},
	})
	assertCheckDocsInvalidPointer(t, err, "/requirements/2")
}

func TestCheckDocumentsEmptyRegistryAndUnknownTargets(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			h, _, _ := openCheckDocsTestHousehold(t, backend)
			ctx := t.Context()

			// Empty store: declared refs yield missing; unresolved native/doc refs yield unknown_target.
			reqs := []planning.CheckDocumentRequirement{
				{Kind: planning.DocumentKindPolicyDec, LinkedRef: "policy:home"},
				{Kind: planning.DocumentKindTrust, LinkedRef: "other:family-binder"},
				{Kind: planning.DocumentKindDeed, LinkedRef: "property:missing-home"},
				{Kind: planning.DocumentKindWill, LinkedRef: "entity:ghost"},
				{Kind: planning.DocumentKindTrust, LinkedRef: "account:missing-ira"},
				{Kind: planning.DocumentKindTrust, LinkedRef: "grant:missing-rsu"},
				{Kind: planning.DocumentKindWill, LinkedRef: "doc:missing-doc"},
			}
			res, err := h.CheckDocuments(ctx, planning.CheckDocumentsRequest{
				AsOf:         "2026-06-30",
				Requirements: reqs,
			})
			if err != nil {
				t.Fatalf("CheckDocuments(empty): %v", err)
			}
			if res.AsOf != "2026-06-30" {
				t.Fatalf("AsOf = %q, want 2026-06-30", res.AsOf)
			}
			if res.Complete {
				t.Fatalf("expected Complete=false on empty registry")
			}
			wantStatuses := []planning.CheckDocumentStatus{
				planning.CheckDocumentStatusMissing,
				planning.CheckDocumentStatusMissing,
				planning.CheckDocumentStatusUnknownTarget,
				planning.CheckDocumentStatusUnknownTarget,
				planning.CheckDocumentStatusUnknownTarget,
				planning.CheckDocumentStatusUnknownTarget,
				planning.CheckDocumentStatusUnknownTarget,
			}
			if len(res.Checks) != len(wantStatuses) {
				t.Fatalf("len(Checks) = %d, want %d", len(res.Checks), len(wantStatuses))
			}
			for i, wantStatus := range wantStatuses {
				row := res.Checks[i]
				if row.Requirement != reqs[i] {
					t.Fatalf("row %d requirement = %+v, want %+v", i, row.Requirement, reqs[i])
				}
				if row.Status != wantStatus {
					t.Fatalf("row %d status = %q, want %q", i, row.Status, wantStatus)
				}
				if row.DocumentIDs == nil || len(row.DocumentIDs) != 0 {
					t.Fatalf("row %d documentIds = %#v, want non-nil empty slice", i, row.DocumentIDs)
				}
			}
			if err := res.Validate(); err != nil {
				t.Fatalf("result Validate failed: %v", err)
			}

			// Verify JSON encodes empty documentIds as [] (never null).
			rawJSON, err := json.Marshal(res)
			if err != nil {
				t.Fatalf("marshal result: %v", err)
			}
			if strings.Contains(string(rawJSON), `"documentIds":null`) {
				t.Fatalf("expected empty array for documentIds, got null in %s", rawJSON)
			}

			// Seed active native targets (still empty document registry) -> missing instead of unknown_target.
			seedCheckDocsProperty(t, h, "home")
			seedCheckDocsEntity(t, h, "ren", planning.HouseholdEntityPerson, "Ren Example")
			seedCheckDocsAccount(t, h, "ira-1")
			seedCheckDocsGrant(t, h, "rsu-1")

			activeReqs := []planning.CheckDocumentRequirement{
				{Kind: planning.DocumentKindDeed, LinkedRef: "property:home"},
				{Kind: planning.DocumentKindWill, LinkedRef: "entity:ren"},
				{Kind: planning.DocumentKindTrust, LinkedRef: "account:ira-1"},
				{Kind: planning.DocumentKindTrust, LinkedRef: "grant:rsu-1"},
			}
			resActive, err := h.CheckDocuments(ctx, planning.CheckDocumentsRequest{
				AsOf:         "2026-06-30",
				Requirements: activeReqs,
			})
			if err != nil {
				t.Fatalf("CheckDocuments(active targets, empty docs): %v", err)
			}
			if resActive.Complete {
				t.Fatalf("expected Complete=false with empty document registry")
			}
			for i, row := range resActive.Checks {
				if row.Status != planning.CheckDocumentStatusMissing || row.DocumentIDs == nil || len(row.DocumentIDs) != 0 {
					t.Fatalf("row %d = %+v, want missing with []", i, row)
				}
			}

			// Archive native targets -> archived native targets become unknown_target.
			if _, err := h.ArchiveRealEstateProperty(ctx, "home", planning.Revision("1")); err != nil {
				t.Fatalf("ArchiveRealEstateProperty: %v", err)
			}
			if _, err := h.ArchiveHouseholdEntity(ctx, planning.ArchiveHouseholdEntityRequest{
				ID:               "ren",
				EffectiveAt:      "2026-06-01",
				ExpectedRevision: planning.Revision("1"),
			}); err != nil {
				t.Fatalf("ArchiveHouseholdEntity: %v", err)
			}
			if _, err := h.ArchiveInvestmentAccount(ctx, "ira-1", planning.Revision("1")); err != nil {
				t.Fatalf("ArchiveInvestmentAccount: %v", err)
			}
			if _, err := h.ArchiveEquityGrant(ctx, "rsu-1", planning.Revision("1")); err != nil {
				t.Fatalf("ArchiveEquityGrant: %v", err)
			}

			resArchived, err := h.CheckDocuments(ctx, planning.CheckDocumentsRequest{
				AsOf:         "2026-06-30",
				Requirements: activeReqs,
			})
			if err != nil {
				t.Fatalf("CheckDocuments(archived targets): %v", err)
			}
			for i, row := range resArchived.Checks {
				if row.Status != planning.CheckDocumentStatusUnknownTarget || row.DocumentIDs == nil || len(row.DocumentIDs) != 0 {
					t.Fatalf("archived target row %d = %+v, want unknown_target with []", i, row)
				}
			}
		})
	}
}

func TestDocumentFreshnessPolicyExpiryAndRenewal(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			h, _, _ := openCheckDocsTestHousehold(t, backend)
			ctx := t.Context()

			homePolicyReq := []planning.CheckDocumentRequirement{
				{Kind: planning.DocumentKindPolicyDec, LinkedRef: "policy:home"},
			}

			// 1. Verified homeowners policy expiring 2026-06-30 (inclusive).
			saveTestDoc(t, h, "2025-07-01", "", planning.DocumentRef{
				ID:            "pol-home-2025",
				Kind:          planning.DocumentKindPolicyDec,
				Title:         "Homeowners Policy Declarations 2025-2026",
				URI:           "file:///synthetic/policies/home-2025.pdf",
				SHA256:        checkDocSHA1,
				EffectiveDate: "2025-07-01",
				ExpiresOn:     "2026-06-30",
				VerifiedAt:    "2025-07-02T12:00:00Z",
				LinkedRefs:    []planning.AssetRef{"policy:home"},
			})

			// June 30 (expiresOn inclusive): current + complete:true.
			jun30, err := h.CheckDocuments(ctx, planning.CheckDocumentsRequest{
				AsOf:         "2026-06-30",
				Requirements: homePolicyReq,
			})
			if err != nil {
				t.Fatalf("CheckDocuments(2026-06-30): %v", err)
			}
			if !jun30.Complete || len(jun30.Checks) != 1 ||
				jun30.Checks[0].Status != planning.CheckDocumentStatusCurrent ||
				!reflect.DeepEqual(jun30.Checks[0].DocumentIDs, []string{"pol-home-2025"}) {
				t.Fatalf("June 30 result = %+v, want current [pol-home-2025] complete=true", jun30)
			}

			// July 1 (day after expiry): expired + complete:false.
			jul1Expired, err := h.CheckDocuments(ctx, planning.CheckDocumentsRequest{
				AsOf:         "2026-07-01",
				Requirements: homePolicyReq,
			})
			if err != nil {
				t.Fatalf("CheckDocuments(2026-07-01 expired): %v", err)
			}
			if jul1Expired.Complete || len(jul1Expired.Checks) != 1 ||
				jul1Expired.Checks[0].Status != planning.CheckDocumentStatusExpired ||
				!reflect.DeepEqual(jul1Expired.Checks[0].DocumentIDs, []string{"pol-home-2025"}) {
				t.Fatalf("July 1 expired result = %+v, want expired [pol-home-2025] complete=false", jul1Expired)
			}

			// 2. Unrelated policy renewal (policy:auto) must NOT restore policy:home.
			saveTestDoc(t, h, "2026-06-15", "", planning.DocumentRef{
				ID:            "pol-auto-2026",
				Kind:          planning.DocumentKindPolicyDec,
				Title:         "Auto Policy Renewal 2026-2027",
				URI:           "file:///synthetic/policies/auto-2026.pdf",
				SHA256:        checkDocSHA2,
				EffectiveDate: "2026-07-01",
				ExpiresOn:     "2027-06-30",
				VerifiedAt:    "2026-06-20T10:00:00Z",
				LinkedRefs:    []planning.AssetRef{"policy:auto"},
			})

			jul1Unrelated, err := h.CheckDocuments(ctx, planning.CheckDocumentsRequest{
				AsOf:         "2026-07-01",
				Requirements: homePolicyReq,
			})
			if err != nil {
				t.Fatalf("CheckDocuments(2026-07-01 unrelated): %v", err)
			}
			if jul1Unrelated.Complete ||
				jul1Unrelated.Checks[0].Status != planning.CheckDocumentStatusExpired ||
				!reflect.DeepEqual(jul1Unrelated.Checks[0].DocumentIDs, []string{"pol-home-2025"}) {
				t.Fatalf("July 1 with unrelated policy = %+v, want expired [pol-home-2025]", jul1Unrelated)
			}

			// 3. Unverified renewal for policy:home beats expired (unverified > expired)
			// and returns only the unverified renewal ID.
			saveTestDoc(t, h, "2026-06-20", "", planning.DocumentRef{
				ID:            "pol-home-2026-draft",
				Kind:          planning.DocumentKindPolicyDec,
				Title:         "Homeowners Renewal Unverified",
				URI:           "file:///synthetic/policies/home-2026-draft.pdf",
				SHA256:        checkDocSHA2,
				EffectiveDate: "2026-07-01",
				ExpiresOn:     "2027-06-30",
				LinkedRefs:    []planning.AssetRef{"policy:home"},
			})

			jul1Unverified, err := h.CheckDocuments(ctx, planning.CheckDocumentsRequest{
				AsOf:         "2026-07-01",
				Requirements: homePolicyReq,
			})
			if err != nil {
				t.Fatalf("CheckDocuments(2026-07-01 unverified): %v", err)
			}
			if jul1Unverified.Complete ||
				jul1Unverified.Checks[0].Status != planning.CheckDocumentStatusUnverified ||
				!reflect.DeepEqual(jul1Unverified.Checks[0].DocumentIDs, []string{"pol-home-2026-draft"}) {
				t.Fatalf("July 1 with unverified renewal = %+v, want unverified [pol-home-2026-draft]", jul1Unverified)
			}

			// 4. Verified renewal for policy:home restores current (current > unverified > expired)
			// and returns only the winning current document ID.
			saveTestDoc(t, h, "2026-06-25", "", planning.DocumentRef{
				ID:            "pol-home-2026-renewal",
				Kind:          planning.DocumentKindPolicyDec,
				Title:         "Homeowners Renewal 2026-2027",
				URI:           "file:///synthetic/policies/home-2026.pdf",
				SHA256:        checkDocSHA2,
				EffectiveDate: "2026-07-01",
				ExpiresOn:     "2027-06-30",
				VerifiedAt:    "2026-07-01T23:59:59.999999999Z",
				LinkedRefs:    []planning.AssetRef{"policy:home"},
			})

			jul1Current, err := h.CheckDocuments(ctx, planning.CheckDocumentsRequest{
				AsOf:         "2026-07-01",
				Requirements: homePolicyReq,
			})
			if err != nil {
				t.Fatalf("CheckDocuments(2026-07-01 verified renewal): %v", err)
			}
			if !jul1Current.Complete ||
				jul1Current.Checks[0].Status != planning.CheckDocumentStatusCurrent ||
				!reflect.DeepEqual(jul1Current.Checks[0].DocumentIDs, []string{"pol-home-2026-renewal"}) {
				t.Fatalf("July 1 verified renewal = %+v, want current [pol-home-2026-renewal] complete=true", jul1Current)
			}

			// Re-checking June 30 still ignores the July 1 renewal (future payload effectiveDate)
			// and returns only pol-home-2025.
			jun30Again, err := h.CheckDocuments(ctx, planning.CheckDocumentsRequest{
				AsOf:         "2026-06-30",
				Requirements: homePolicyReq,
			})
			if err != nil {
				t.Fatalf("CheckDocuments(2026-06-30 after renewal): %v", err)
			}
			if !jun30Again.Complete ||
				jun30Again.Checks[0].Status != planning.CheckDocumentStatusCurrent ||
				!reflect.DeepEqual(jun30Again.Checks[0].DocumentIDs, []string{"pol-home-2025"}) {
				t.Fatalf("June 30 after renewal = %+v, want current [pol-home-2025]", jun30Again)
			}
		})
	}
}

func TestDocumentFreshnessDeedAttestationAndZeroFileIO(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			h, _, _ := openCheckDocsTestHousehold(t, backend)
			ctx := t.Context()

			seedCheckDocsProperty(t, h, "home")

			// Construct a synthetic nonexistent file:/// URI and verify the path does not exist locally.
			nonexistentPath := filepath.Join(t.TempDir(), "does-not-exist", "home-deed.pdf")
			if _, statErr := os.Stat(nonexistentPath); !errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("expected synthetic file path to not exist, statErr=%v", statErr)
			}
			syntheticURI := "file:///" + strings.TrimPrefix(filepath.ToSlash(nonexistentPath), "/")

			deedReq := []planning.CheckDocumentRequirement{
				{Kind: planning.DocumentKindDeed, LinkedRef: "property:home"},
			}

			// Case A: Single revision with verifiedAt at exact start of July 2 UTC (00:00:00Z).
			// Omitted expiresOn means no recorded expiry.
			env1 := saveTestDoc(t, h, "2026-05-01", "", planning.DocumentRef{
				ID:            "deed-home",
				Kind:          planning.DocumentKindDeed,
				Title:         "Home Recorded Deed",
				URI:           syntheticURI,
				SHA256:        checkDocSHA1,
				EffectiveDate: "2026-05-01",
				VerifiedAt:    "2026-07-02T00:00:00Z",
				LinkedRefs:    []planning.AssetRef{"property:home"},
			})

			// On July 1: verifiedAt is after 2026-07-01T23:59:59.999999999Z -> unverified, complete:false.
			jul1, err := h.CheckDocuments(ctx, planning.CheckDocumentsRequest{
				AsOf:         "2026-07-01",
				Requirements: deedReq,
			})
			if err != nil {
				t.Fatalf("CheckDocuments(2026-07-01): %v", err)
			}
			if jul1.Complete ||
				jul1.Checks[0].Status != planning.CheckDocumentStatusUnverified ||
				!reflect.DeepEqual(jul1.Checks[0].DocumentIDs, []string{"deed-home"}) {
				t.Fatalf("July 1 deed = %+v, want unverified [deed-home] complete=false", jul1)
			}

			// On July 2: verifiedAt <= 2026-07-02T23:59:59.999999999Z -> current, complete:true.
			jul2, err := h.CheckDocuments(ctx, planning.CheckDocumentsRequest{
				AsOf:         "2026-07-02",
				Requirements: deedReq,
			})
			if err != nil {
				t.Fatalf("CheckDocuments(2026-07-02): %v", err)
			}
			if !jul2.Complete ||
				jul2.Checks[0].Status != planning.CheckDocumentStatusCurrent ||
				!reflect.DeepEqual(jul2.Checks[0].DocumentIDs, []string{"deed-home"}) {
				t.Fatalf("July 2 deed = %+v, want current [deed-home] complete=true", jul2)
			}

			// Far future date still current when expiresOn is omitted.
			futureRes, err := h.CheckDocuments(ctx, planning.CheckDocumentsRequest{
				AsOf:         "2040-12-31",
				Requirements: deedReq,
			})
			if err != nil {
				t.Fatalf("CheckDocuments(2040-12-31): %v", err)
			}
			if !futureRes.Complete || futureRes.Checks[0].Status != planning.CheckDocumentStatusCurrent {
				t.Fatalf("omitted expiresOn far-future = %+v, want current complete=true", futureRes)
			}

			// Case B: Multi-revision transition — replacing URI clears attestation on rev 2
			// effective 2026-08-01, so July 15 remains current while August 1 becomes unverified.
			saveTestDoc(t, h, "2026-08-01", env1.Revision, planning.DocumentRef{
				ID:            "deed-home",
				Kind:          planning.DocumentKindDeed,
				Title:         "Home Recorded Deed Rescan",
				URI:           "file:///nonexistent/planfi-synthetic/home-deed-v2.pdf",
				SHA256:        checkDocSHA2,
				EffectiveDate: "2026-05-01",
				VerifiedAt:    "2026-07-02T00:00:00Z", // carried over -> cleared by SaveDocumentRef
				LinkedRefs:    []planning.AssetRef{"property:home"},
			})

			jul15, err := h.CheckDocuments(ctx, planning.CheckDocumentsRequest{
				AsOf:         "2026-07-15",
				Requirements: deedReq,
			})
			if err != nil {
				t.Fatalf("CheckDocuments(2026-07-15): %v", err)
			}
			if !jul15.Complete || jul15.Checks[0].Status != planning.CheckDocumentStatusCurrent {
				t.Fatalf("July 15 before URI change = %+v, want current", jul15)
			}

			aug1, err := h.CheckDocuments(ctx, planning.CheckDocumentsRequest{
				AsOf:         "2026-08-01",
				Requirements: deedReq,
			})
			if err != nil {
				t.Fatalf("CheckDocuments(2026-08-01): %v", err)
			}
			if aug1.Complete || aug1.Checks[0].Status != planning.CheckDocumentStatusUnverified {
				t.Fatalf("Aug 1 after URI change = %+v, want unverified", aug1)
			}

			// Case C: End-of-UTC-day nanosecond boundary on a separate property.
			seedCheckDocsProperty(t, h, "cabin")
			saveTestDoc(t, h, "2026-05-01", "", planning.DocumentRef{
				ID:            "deed-cabin",
				Kind:          planning.DocumentKindDeed,
				Title:         "Cabin Deed",
				URI:           "file:///nonexistent/planfi-synthetic/cabin-deed.pdf",
				SHA256:        checkDocSHA1,
				EffectiveDate: "2026-05-01",
				VerifiedAt:    "2026-07-01T23:59:59.999999999Z",
				LinkedRefs:    []planning.AssetRef{"property:cabin"},
			})
			cabinJul1, err := h.CheckDocuments(ctx, planning.CheckDocumentsRequest{
				AsOf: "2026-07-01",
				Requirements: []planning.CheckDocumentRequirement{
					{Kind: planning.DocumentKindDeed, LinkedRef: "property:cabin"},
				},
			})
			if err != nil {
				t.Fatalf("CheckDocuments(cabin 2026-07-01): %v", err)
			}
			if !cabinJul1.Complete || cabinJul1.Checks[0].Status != planning.CheckDocumentStatusCurrent {
				t.Fatalf("cabin at 23:59:59.999999999Z = %+v, want current complete=true", cabinJul1)
			}
		})
	}
}

func TestDocumentFreshnessTaxYearPOAScopingAndHouseholdWideExclusion(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			h, _, _ := openCheckDocsTestHousehold(t, backend)
			ctx := t.Context()

			seedCheckDocsEntity(t, h, "ren", planning.HouseholdEntityPerson, "Ren Example")
			seedCheckDocsEntity(t, h, "sam", planning.HouseholdEntityPerson, "Sam Example")
			seedCheckDocsEntity(t, h, "family-trust", planning.HouseholdEntityTrust, "Example Revocable Trust")
			seedCheckDocsProperty(t, h, "home")

			// Ren has 2024 1040 (NOT 2025) and Financial POA (NOT Medical POA).
			saveTestDoc(t, h, "2025-04-15", "", planning.DocumentRef{
				ID:            "ren-1040-2024",
				Kind:          planning.DocumentKind1040,
				Title:         "Ren 2024 Form 1040",
				URI:           "file:///synthetic/tax/ren-2024-1040.pdf",
				SHA256:        checkDocSHA1,
				EffectiveDate: "2025-04-15",
				VerifiedAt:    "2025-04-16T12:00:00Z",
				TaxYear:       2024,
				LinkedRefs:    []planning.AssetRef{"entity:ren"},
			})
			saveTestDoc(t, h, "2025-02-01", "", planning.DocumentRef{
				ID:            "ren-poa-fin",
				Kind:          planning.DocumentKindPOA,
				Title:         "Ren Financial POA",
				URI:           "file:///synthetic/estate/ren-poa-fin.pdf",
				SHA256:        checkDocSHA1,
				EffectiveDate: "2025-02-01",
				VerifiedAt:    "2025-02-02T12:00:00Z",
				POAType:       planning.POATypeFinancial,
				LinkedRefs:    []planning.AssetRef{"entity:ren"},
			})

			// Unrelated person Sam has a verified Medical POA — must NOT satisfy Ren's Medical POA.
			saveTestDoc(t, h, "2025-02-01", "", planning.DocumentRef{
				ID:            "sam-poa-med",
				Kind:          planning.DocumentKindPOA,
				Title:         "Sam Medical POA",
				URI:           "file:///synthetic/estate/sam-poa-med.pdf",
				SHA256:        checkDocSHA2,
				EffectiveDate: "2025-02-01",
				VerifiedAt:    "2025-02-02T12:00:00Z",
				POAType:       planning.POATypeMedical,
				LinkedRefs:    []planning.AssetRef{"entity:sam"},
			})

			// Household-wide documents (empty linkedRefs) must NOT satisfy any scoped requirement.
			saveTestDoc(t, h, "2026-04-15", "", planning.DocumentRef{
				ID:            "hh-1040-2025",
				Kind:          planning.DocumentKind1040,
				Title:         "Unscoped 2025 Form 1040",
				URI:           "file:///synthetic/tax/unscoped-2025-1040.pdf",
				SHA256:        checkDocSHA1,
				EffectiveDate: "2026-04-15",
				VerifiedAt:    "2026-04-16T12:00:00Z",
				TaxYear:       2025,
				LinkedRefs:    []planning.AssetRef{},
			})
			saveTestDoc(t, h, "2026-01-10", "", planning.DocumentRef{
				ID:            "hh-poa-med",
				Kind:          planning.DocumentKindPOA,
				Title:         "Unscoped Medical POA",
				URI:           "file:///synthetic/estate/unscoped-poa-med.pdf",
				SHA256:        checkDocSHA1,
				EffectiveDate: "2026-01-10",
				VerifiedAt:    "2026-01-10T12:00:00Z",
				POAType:       planning.POATypeMedical,
				LinkedRefs:    []planning.AssetRef{},
			})

			// Non-core documents (capital_improvement, w2, statement) linked to the same subjects must be ignored.
			saveTestDoc(t, h, "2026-03-01", "", planning.DocumentRef{
				ID:            "home-roof-receipt",
				Kind:          planning.DocumentKindCapitalImprovement,
				Title:         "Roof Replacement Receipt",
				URI:           "file:///synthetic/home/roof.pdf",
				SHA256:        checkDocSHA1,
				EffectiveDate: "2026-03-01",
				VerifiedAt:    "2026-03-02T12:00:00Z",
				LinkedRefs:    []planning.AssetRef{"property:home"},
			})
			saveTestDoc(t, h, "2026-02-01", "", planning.DocumentRef{
				ID:            "ren-w2-2025",
				Kind:          planning.DocumentKindW2,
				Title:         "Ren 2025 W-2",
				URI:           "file:///synthetic/tax/ren-w2-2025.pdf",
				SHA256:        checkDocSHA1,
				EffectiveDate: "2026-02-01",
				VerifiedAt:    "2026-02-02T12:00:00Z",
				LinkedRefs:    []planning.AssetRef{"entity:ren"},
			})

			// Also verify trust + will core kinds.
			saveTestDoc(t, h, "2025-01-15", "", planning.DocumentRef{
				ID:            "trust-instrument",
				Kind:          planning.DocumentKindTrust,
				Title:         "Example Revocable Trust Agreement",
				URI:           "file:///synthetic/estate/trust.pdf",
				SHA256:        checkDocSHA1,
				EffectiveDate: "2025-01-15",
				VerifiedAt:    "2025-01-20T12:00:00Z",
				LinkedRefs:    []planning.AssetRef{"entity:family-trust", "entity:ren"},
			})
			saveTestDoc(t, h, "2025-01-15", "", planning.DocumentRef{
				ID:            "ren-will",
				Kind:          planning.DocumentKindWill,
				Title:         "Ren Pour-Over Will",
				URI:           "file:///synthetic/estate/ren-will.pdf",
				SHA256:        checkDocSHA2,
				EffectiveDate: "2025-01-15",
				VerifiedAt:    "2025-01-20T12:00:00Z",
				LinkedRefs:    []planning.AssetRef{"entity:ren"},
			})

			// Evaluate Ren's checklist (mixed current + missing).
			reqs := []planning.CheckDocumentRequirement{
				{Kind: planning.DocumentKind1040, LinkedRef: "entity:ren", TaxYear: 2025},
				{Kind: planning.DocumentKindPOA, LinkedRef: "entity:ren", POAType: planning.POATypeFinancial},
				{Kind: planning.DocumentKindPOA, LinkedRef: "entity:ren", POAType: planning.POATypeMedical},
				{Kind: planning.DocumentKind1040, LinkedRef: "entity:ren", TaxYear: 2024},
				{Kind: planning.DocumentKindTrust, LinkedRef: "entity:family-trust"},
				{Kind: planning.DocumentKindWill, LinkedRef: "entity:ren"},
				{Kind: planning.DocumentKindDeed, LinkedRef: "property:home"},
				{Kind: planning.DocumentKindPOA, LinkedRef: "entity:sam", POAType: planning.POATypeMedical},
			}
			res, err := h.CheckDocuments(ctx, planning.CheckDocumentsRequest{
				AsOf:         "2026-06-30",
				Requirements: reqs,
			})
			if err != nil {
				t.Fatalf("CheckDocuments: %v", err)
			}
			if res.Complete {
				t.Fatalf("expected Complete=false because Ren 2025 1040, Ren medical POA, and home deed are missing")
			}

			want := []struct {
				status planning.CheckDocumentStatus
				ids    []string
			}{
				{planning.CheckDocumentStatusMissing, []string{}},
				{planning.CheckDocumentStatusCurrent, []string{"ren-poa-fin"}},
				{planning.CheckDocumentStatusMissing, []string{}},
				{planning.CheckDocumentStatusCurrent, []string{"ren-1040-2024"}},
				{planning.CheckDocumentStatusCurrent, []string{"trust-instrument"}},
				{planning.CheckDocumentStatusCurrent, []string{"ren-will"}},
				{planning.CheckDocumentStatusMissing, []string{}},
				{planning.CheckDocumentStatusCurrent, []string{"sam-poa-med"}},
			}
			if len(res.Checks) != len(want) {
				t.Fatalf("len(Checks) = %d, want %d", len(res.Checks), len(want))
			}
			for i, w := range want {
				got := res.Checks[i]
				if got.Requirement != reqs[i] || got.Status != w.status || !reflect.DeepEqual(got.DocumentIDs, w.ids) {
					t.Fatalf("row %d = %+v, want status=%q ids=%v", i, got, w.status, w.ids)
				}
			}

			// Subset containing only satisfied requirements returns complete:true.
			satisfiedRes, err := h.CheckDocuments(ctx, planning.CheckDocumentsRequest{
				AsOf: "2026-06-30",
				Requirements: []planning.CheckDocumentRequirement{
					{Kind: planning.DocumentKindPOA, LinkedRef: "entity:ren", POAType: planning.POATypeFinancial},
					{Kind: planning.DocumentKindTrust, LinkedRef: "entity:family-trust"},
					{Kind: planning.DocumentKindWill, LinkedRef: "entity:ren"},
				},
			})
			if err != nil {
				t.Fatalf("CheckDocuments(satisfied): %v", err)
			}
			if !satisfiedRes.Complete {
				t.Fatalf("expected Complete=true when all requested rows are current, got %+v", satisfiedRes)
			}
		})
	}
}

func TestCheckDocumentsBiTemporalEffectiveDateTombstoneAndSorting(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			h, _, _ := openCheckDocsTestHousehold(t, backend)
			ctx := t.Context()

			seedCheckDocsEntity(t, h, "family-trust", planning.HouseholdEntityTrust, "Example Trust")
			trustReq := []planning.CheckDocumentRequirement{
				{Kind: planning.DocumentKindTrust, LinkedRef: "entity:family-trust"},
			}

			// 1. Backdated document: envelope effectiveAt 2026-03-01, payload effectiveDate 2026-03-01.
			envBackdated := saveTestDoc(t, h, "2026-03-01", "", planning.DocumentRef{
				ID:            "trust-z",
				Kind:          planning.DocumentKindTrust,
				Title:         "Trust Instrument Z",
				URI:           "file:///synthetic/estate/trust-z.pdf",
				SHA256:        checkDocSHA1,
				EffectiveDate: "2026-03-01",
				VerifiedAt:    "2026-03-01T10:00:00Z",
				LinkedRefs:    []planning.AssetRef{"entity:family-trust"},
			})

			// Before backdated effectiveAt: absent -> missing.
			feb28, err := h.CheckDocuments(ctx, planning.CheckDocumentsRequest{
				AsOf:         "2026-02-28",
				Requirements: trustReq,
			})
			if err != nil {
				t.Fatalf("CheckDocuments(2026-02-28): %v", err)
			}
			if feb28.Checks[0].Status != planning.CheckDocumentStatusMissing {
				t.Fatalf("2026-02-28 status = %q, want missing", feb28.Checks[0].Status)
			}

			// On backdated effectiveAt: present -> current.
			mar1, err := h.CheckDocuments(ctx, planning.CheckDocumentsRequest{
				AsOf:         "2026-03-01",
				Requirements: trustReq,
			})
			if err != nil {
				t.Fatalf("CheckDocuments(2026-03-01): %v", err)
			}
			if !mar1.Complete || !reflect.DeepEqual(mar1.Checks[0].DocumentIDs, []string{"trust-z"}) {
				t.Fatalf("2026-03-01 = %+v, want current [trust-z]", mar1)
			}

			// 2. Future payload effectiveDate: envelope effectiveAt 2026-04-01, payload effectiveDate 2026-05-01.
			saveTestDoc(t, h, "2026-04-01", "", planning.DocumentRef{
				ID:            "trust-a",
				Kind:          planning.DocumentKindTrust,
				Title:         "Trust Amendment A",
				URI:           "file:///synthetic/estate/trust-a.pdf",
				SHA256:        checkDocSHA2,
				EffectiveDate: "2026-05-01",
				VerifiedAt:    "2026-04-02T12:00:00Z",
				LinkedRefs:    []planning.AssetRef{"entity:family-trust"},
			})

			// On 2026-04-15: trust-a envelope exists, but payload effectiveDate 2026-05-01 > asOf -> excluded!
			apr15, err := h.CheckDocuments(ctx, planning.CheckDocumentsRequest{
				AsOf:         "2026-04-15",
				Requirements: trustReq,
			})
			if err != nil {
				t.Fatalf("CheckDocuments(2026-04-15): %v", err)
			}
			if !reflect.DeepEqual(apr15.Checks[0].DocumentIDs, []string{"trust-z"}) {
				t.Fatalf("2026-04-15 documentIds = %v, want [trust-z] (future payload effectiveDate excluded)", apr15.Checks[0].DocumentIDs)
			}

			// On 2026-05-01: both trust-a and trust-z are current -> sorted ascending ["trust-a", "trust-z"].
			may1, err := h.CheckDocuments(ctx, planning.CheckDocumentsRequest{
				AsOf:         "2026-05-01",
				Requirements: trustReq,
			})
			if err != nil {
				t.Fatalf("CheckDocuments(2026-05-01): %v", err)
			}
			if !may1.Complete || !reflect.DeepEqual(may1.Checks[0].DocumentIDs, []string{"trust-a", "trust-z"}) {
				t.Fatalf("2026-05-01 = %+v, want current [trust-a trust-z]", may1)
			}

			// 3. Tombstone trust-z effective 2026-06-15 -> present on 2026-06-14, absent on 2026-06-15.
			if _, err := h.ArchiveDocumentRef(ctx, planning.ArchiveDocumentRefRequest{
				ID:               "trust-z",
				EffectiveAt:      "2026-06-15",
				ExpectedRevision: envBackdated.Revision,
			}); err != nil {
				t.Fatalf("ArchiveDocumentRef(trust-z): %v", err)
			}

			jun14, err := h.CheckDocuments(ctx, planning.CheckDocumentsRequest{
				AsOf:         "2026-06-14",
				Requirements: trustReq,
			})
			if err != nil {
				t.Fatalf("CheckDocuments(2026-06-14): %v", err)
			}
			if !reflect.DeepEqual(jun14.Checks[0].DocumentIDs, []string{"trust-a", "trust-z"}) {
				t.Fatalf("2026-06-14 documentIds = %v, want [trust-a trust-z]", jun14.Checks[0].DocumentIDs)
			}

			jun15, err := h.CheckDocuments(ctx, planning.CheckDocumentsRequest{
				AsOf:         "2026-06-15",
				Requirements: trustReq,
			})
			if err != nil {
				t.Fatalf("CheckDocuments(2026-06-15): %v", err)
			}
			if !reflect.DeepEqual(jun15.Checks[0].DocumentIDs, []string{"trust-a"}) {
				t.Fatalf("2026-06-15 documentIds = %v, want [trust-a] (tombstoned trust-z absent)", jun15.Checks[0].DocumentIDs)
			}

			// Archive trust-a as well on 2026-06-20 -> missing on 2026-06-20.
			if _, err := h.ArchiveDocumentRef(ctx, planning.ArchiveDocumentRefRequest{
				ID:               "trust-a",
				EffectiveAt:      "2026-06-20",
				ExpectedRevision: planning.Revision("1"),
			}); err != nil {
				t.Fatalf("ArchiveDocumentRef(trust-a): %v", err)
			}

			jun20, err := h.CheckDocuments(ctx, planning.CheckDocumentsRequest{
				AsOf:         "2026-06-20",
				Requirements: trustReq,
			})
			if err != nil {
				t.Fatalf("CheckDocuments(2026-06-20): %v", err)
			}
			if jun20.Complete || jun20.Checks[0].Status != planning.CheckDocumentStatusMissing || len(jun20.Checks[0].DocumentIDs) != 0 {
				t.Fatalf("2026-06-20 after all archived = %+v, want missing []", jun20)
			}
		})
	}
}

func TestCheckDocumentsRedactionDeterminismAndReadOnlyInvariance(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			h, _, dbPath := openCheckDocsTestHousehold(t, backend)
			ctx := t.Context()

			// Seed Budget opening cash ($10.07), property, document with private URI, and advisor with PII.
			if _, err := h.SetOpeningCash(ctx, "2026-05-01", planning.USDFromCents(1007), ""); err != nil {
				t.Fatalf("SetOpeningCash: %v", err)
			}
			seedCheckDocsProperty(t, h, "home")
			saveTestDoc(t, h, "2026-05-01", "", planning.DocumentRef{
				ID:            "deed-a",
				Kind:          planning.DocumentKindDeed,
				Title:         "Confidential Home Deed Title",
				URI:           "file:///private-vault/sensitive/home-deed.pdf",
				SHA256:        checkDocSHA1,
				EffectiveDate: "2026-05-01",
				VerifiedAt:    "2026-05-02T12:00:00Z",
				LinkedRefs:    []planning.AssetRef{"property:home"},
			})
			if _, err := h.SaveAdvisorContact(ctx, planning.SaveAdvisorContactRequest{
				EffectiveAt: "2026-05-01",
				Payload: planning.AdvisorContact{
					ID:         "pat-attorney",
					Role:       planning.AdvisorRoleEstateAttorney,
					Name:       "Pat Counsel",
					Firm:       "Example LLP",
					Email:      "pat.counsel@example.test",
					Phone:      "+1-555-0199",
					Notes:      "Private advisor notes must never leak",
					LinkedRefs: []planning.AssetRef{"doc:deed-a", "property:home"},
				},
			}); err != nil {
				t.Fatalf("SaveAdvisorContact: %v", err)
			}

			stateBefore, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatalf("StateSummary(before): %v", err)
			}
			monthBefore, err := h.MonthlyBudget(ctx, "2026-05")
			if err != nil {
				t.Fatalf("MonthlyBudget(before): %v", err)
			}
			var hashBefore string
			if dbPath != "" {
				hashBefore = fileSHA256Hex(t, dbPath)
			}

			req := planning.CheckDocumentsRequest{
				AsOf: "2026-06-30",
				Requirements: []planning.CheckDocumentRequirement{
					{Kind: planning.DocumentKindDeed, LinkedRef: "property:home"},
					{Kind: planning.DocumentKindPolicyDec, LinkedRef: "policy:home"},
				},
			}

			res1, err := h.CheckDocuments(ctx, req)
			if err != nil {
				t.Fatalf("CheckDocuments(run 1): %v", err)
			}
			res2, err := h.CheckDocuments(ctx, req)
			if err != nil {
				t.Fatalf("CheckDocuments(run 2): %v", err)
			}

			if !reflect.DeepEqual(res1, res2) {
				t.Fatalf("repeated CheckDocuments runs differed:\nrun1=%+v\nrun2=%+v", res1, res2)
			}
			raw1, err := json.Marshal(res1)
			if err != nil {
				t.Fatalf("marshal res1: %v", err)
			}
			raw2, err := json.Marshal(res2)
			if err != nil {
				t.Fatalf("marshal res2: %v", err)
			}
			if string(raw1) != string(raw2) {
				t.Fatalf("repeated CheckDocuments JSON differed:\n%s\nvs\n%s", raw1, raw2)
			}

			// Verify zero URI, digest, title, or advisor contact PII leakage.
			serialized := string(raw1)
			for _, forbidden := range []string{
				"file:///",
				"private-vault",
				checkDocSHA1,
				"Confidential Home Deed Title",
				"Pat Counsel",
				"Example LLP",
				"pat.counsel@example.test",
				"555-0199",
				"Private advisor notes",
			} {
				if strings.Contains(serialized, forbidden) {
					t.Fatalf("CheckDocumentsResult leaked %q in %s", forbidden, serialized)
				}
			}

			// Verify read-only invariance: counts, digest, budget opening cash, and SQLite bytes unchanged.
			stateAfter, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatalf("StateSummary(after): %v", err)
			}
			if !reflect.DeepEqual(stateBefore, stateAfter) {
				t.Fatalf("HouseholdState mutated by CheckDocuments:\nbefore=%+v\nafter=%+v", stateBefore, stateAfter)
			}
			monthAfter, err := h.MonthlyBudget(ctx, "2026-05")
			if err != nil {
				t.Fatalf("MonthlyBudget(after): %v", err)
			}
			if !reflect.DeepEqual(monthBefore, monthAfter) {
				t.Fatalf("BudgetMonth mutated by CheckDocuments:\nbefore=%+v\nafter=%+v", monthBefore, monthAfter)
			}
			gotOpen, ok := monthAfter.Opening.Value()
			if !ok || gotOpen.Cents() != 1007 {
				t.Fatalf("Budget opening cash = (%v, %v), want ($10.07, true)", gotOpen, ok)
			}
			if dbPath != "" {
				hashAfter := fileSHA256Hex(t, dbPath)
				if hashBefore != hashAfter {
					t.Fatalf("SQLite file bytes changed on read-only CheckDocuments: before=%s after=%s", hashBefore, hashAfter)
				}
			}
		})
	}
}

func TestCheckDocumentsFailClosedUnsupportedSchemaAndCorruptRecord(t *testing.T) {
	ctx := t.Context()

	t.Run("unsupported_schema_version", func(t *testing.T) {
		h, st, _ := openCheckDocsTestHousehold(t, "memory")
		futureEnv := `{"schemaVersion":99,"revision":"1","status":"active","effectiveAt":"2026-05-01","recordedAt":"2026-05-01T12:00:00Z","payload":{"id":"future-doc"}}`
		recBytes, err := json.Marshal(storage.RevisionRecord{Revision: 1, Envelope: futureEnv})
		if err != nil {
			t.Fatal(err)
		}
		if err := st.Update(ctx, func(tx household.Writer) error {
			return tx.Put(household.Key{Collection: "v1/documentrefrev", Parts: []string{"future-doc", storage.FormatRevisionKey(1)}}, recBytes)
		}); err != nil {
			t.Fatal(err)
		}

		_, err = h.CheckDocuments(ctx, planning.CheckDocumentsRequest{
			AsOf: "2026-06-30",
			Requirements: []planning.CheckDocumentRequirement{
				{Kind: planning.DocumentKindPolicyDec, LinkedRef: "policy:home"},
			},
		})
		if !errors.Is(err, planning.ErrUnsupportedSchemaVersion) {
			t.Fatalf("expected ErrUnsupportedSchemaVersion, got %v", err)
		}
	})

	t.Run("corrupt_stored_payload_no_uri_leak_and_not_invalid_input", func(t *testing.T) {
		h, st, _ := openCheckDocsTestHousehold(t, "memory")
		secretURI := "https://secret-leak.example/private/file.pdf"
		corruptPayload, err := json.Marshal(map[string]any{
			"id":            "bad-doc",
			"kind":          "policy_dec",
			"title":         "Corrupt Doc",
			"uri":           secretURI,
			"sha256":        checkDocSHA1,
			"effectiveDate": "2026-05-01",
			"linkedRefs":    []string{"policy:home"},
		})
		if err != nil {
			t.Fatal(err)
		}
		seedRawAuditRevision(
			t,
			st,
			"v1/documentrefrev",
			[]string{"bad-doc"},
			1,
			storage.EnvelopeStatusActive,
			"2026-05-01",
			"2026-05-01T12:00:00Z",
			"",
			"",
			"",
			corruptPayload,
		)

		_, err = h.CheckDocuments(ctx, planning.CheckDocumentsRequest{
			AsOf: "2026-06-30",
			Requirements: []planning.CheckDocumentRequirement{
				{Kind: planning.DocumentKindPolicyDec, LinkedRef: "policy:home"},
			},
		})
		if err == nil {
			t.Fatalf("expected error on corrupt stored DocumentRef, got nil")
		}
		if errors.Is(err, planning.ErrInvalidInput) {
			t.Fatalf("corrupt stored record must not surface as ErrInvalidInput, got %v", err)
		}
		if strings.Contains(err.Error(), secretURI) || strings.Contains(err.Error(), "secret-leak.example") {
			t.Fatalf("error diagnostic leaked stored URI: %v", err)
		}
	})
}
