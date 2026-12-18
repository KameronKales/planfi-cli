package planning_test

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/KameronKales/planfi-cli/examples"
	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/internal/storage"
	"github.com/KameronKales/planfi-cli/planning"
)

func openInsurancePolicyTestHousehold(t *testing.T, backend string) (*planning.Household, household.Store) {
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
		path := filepath.Join(t.TempDir(), "insurance-policies.sqlite")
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

func seedInsuranceEntity(t *testing.T, h *planning.Household, id string, kind planning.HouseholdEntityKind, name string) planning.VersionedEnvelope[planning.HouseholdEntity] {
	t.Helper()
	env, err := h.SaveHouseholdEntity(t.Context(), planning.SaveHouseholdEntityRequest{
		Payload: planning.HouseholdEntity{
			ID:          id,
			Kind:        kind,
			DisplayName: name,
		},
		EffectiveAt: "2026-01-15",
	})
	if err != nil {
		t.Fatalf("SaveHouseholdEntity(%s): %v", id, err)
	}
	return env
}

func seedInsuranceDoc(t *testing.T, h *planning.Household, id string) planning.VersionedEnvelope[planning.DocumentRef] {
	t.Helper()
	env, err := h.SaveDocumentRef(t.Context(), planning.SaveDocumentRefRequest{
		Payload: planning.DocumentRef{
			ID:            id,
			Kind:          planning.DocumentKindPolicyDec,
			Title:         "Policy Declaration " + id,
			URI:           "file:///vault/" + id + ".pdf",
			SHA256:        testDocSHA1,
			EffectiveDate: "2026-01-15",
		},
		EffectiveAt: "2026-01-15",
	})
	if err != nil {
		t.Fatalf("SaveDocumentRef(%s): %v", id, err)
	}
	return env
}

func TestInsurancePolicyCRUDLifecycleConcurrencyAndFilters(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			h, st := openInsurancePolicyTestHousehold(t, backend)

			// 1. Empty listing returns non-nil [] (JSON "[]"), missing/invalid Get/List fail cleanly.
			emptyList, err := h.ListInsurancePolicies(ctx, planning.ListInsurancePoliciesRequest{})
			if err != nil || emptyList == nil || len(emptyList) != 0 {
				t.Fatalf("empty ListInsurancePolicies = (%#v, %v)", emptyList, err)
			}
			if raw, err := json.Marshal(emptyList); err != nil || string(raw) != "[]" {
				t.Fatalf("empty ListInsurancePolicies JSON = %q (%v)", string(raw), err)
			}
			if _, err := h.GetInsurancePolicy(ctx, "missing-pol"); !errors.Is(err, planning.ErrNotFound) {
				t.Fatalf("GetInsurancePolicy(missing) err = %v, want ErrNotFound", err)
			}
			if _, err := h.GetInsurancePolicy(ctx, "BAD ID"); !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("GetInsurancePolicy(invalid) err = %v, want ErrInvalidInput", err)
			} else {
				assertOwnershipInvalidPointer(t, err, "/id")
			}
			if _, err := h.ListInsurancePolicies(ctx, planning.ListInsurancePoliciesRequest{Kind: "bogus"}); !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("ListInsurancePolicies(invalid kind) err = %v, want ErrInvalidInput", err)
			} else {
				assertOwnershipInvalidPointer(t, err, "/kind")
			}

			// 2. Seed active entities, docs, and a recurring expense.
			seedInsuranceEntity(t, h, "alex", planning.HouseholdEntityPerson, "Alex Rivera")
			seedInsuranceEntity(t, h, "sam", planning.HouseholdEntityPerson, "Sam Rivera")
			seedInsuranceEntity(t, h, "trust-ilit", planning.HouseholdEntityTrust, "Rivera ILIT")
			seedInsuranceDoc(t, h, "dec-a")
			seedInsuranceDoc(t, h, "dec-b")
			if _, err := h.SaveEntry(ctx, planning.Entry{
				ID:        "term-prem",
				Name:      "Term Life Premium",
				Kind:      planning.Expense,
				Frequency: planning.Annual,
				StartDate: "2026-01-15",
				Amount:    planning.USDFromCents(240000),
			}, ""); err != nil {
				t.Fatalf("SaveEntry(term-prem): %v", err)
			}

			// 3. Create policy with unsorted beneficiaries & documentRefIds -> canonicalized on return.
			basePayload := planning.InsurancePolicy{
				ID:                "term-life-1",
				Kind:              planning.InsurancePolicyTermLife,
				Carrier:           "  Acme Life Insurance  ",
				PolicyNumber:      "  POL-1001  ",
				EmployerSponsored: false,
				InsuredEntityID:   "alex",
				OwnerEntityID:     "trust-ilit",
				LinkedExpenseID:   "term-prem",
				CoverageAmount:    planning.USDFromCents(100000000),
				Deductible:        planning.USDFromCents(0),
				AnnualPremium:     planning.USDFromCents(240000),
				RenewalDate:       "2027-01-15",
				TermEndDate:       "2046-01-15",
				Beneficiaries: &planning.PolicyBeneficiaries{
					Primary: []planning.PolicyBeneficiaryShare{
						{EntityID: "trust-ilit", Bps: 4000},
						{EntityID: "sam", Bps: 6000},
					},
					Contingent: []planning.PolicyBeneficiaryShare{
						{EntityID: "sam", Bps: 10000},
					},
				},
				DocumentRefIDs: []string{"dec-b", "dec-a"},
			}
			rev1, err := h.SaveInsurancePolicy(ctx, planning.SaveInsurancePolicyRequest{
				Payload:       basePayload,
				EffectiveAt:   "2026-02-01",
				ActorEntityID: "entity:alex",
				SourceDocID:   "doc:dec-a",
				ProposalID:    "prop-1",
			})
			if err != nil {
				t.Fatalf("SaveInsurancePolicy create: %v", err)
			}
			if rev1.Revision != "1" || rev1.Status != planning.EnvelopeStatusActive || rev1.SchemaVersion != planning.InsurancePolicySchemaVersion {
				t.Fatalf("unexpected rev1 envelope: %+v", rev1)
			}
			if rev1.Payload.Carrier != "Acme Life Insurance" || rev1.Payload.PolicyNumber != "POL-1001" {
				t.Fatalf("expected trimmed carrier/policyNumber, got %+v", rev1.Payload)
			}
			if !reflect.DeepEqual(rev1.Payload.DocumentRefIDs, []string{"dec-a", "dec-b"}) {
				t.Fatalf("expected sorted documentRefIds, got %v", rev1.Payload.DocumentRefIDs)
			}
			if rev1.Payload.Beneficiaries.Primary[0].EntityID != "sam" || rev1.Payload.Beneficiaries.Primary[1].EntityID != "trust-ilit" {
				t.Fatalf("expected sorted primary beneficiaries, got %+v", rev1.Payload.Beneficiaries.Primary)
			}

			// Duplicate create without expectedRevision -> ErrAlreadyExists, 0 revisions appended.
			if _, err := h.SaveInsurancePolicy(ctx, planning.SaveInsurancePolicyRequest{
				Payload:     basePayload,
				EffectiveAt: "2026-02-02",
			}); !errors.Is(err, planning.ErrAlreadyExists) {
				t.Fatalf("duplicate create err = %v, want ErrAlreadyExists", err)
			}
			if n := countCollectionRows(t, st, "v1/insurancepolicyrev"); n != 1 {
				t.Fatalf("revision count after duplicate create = %d, want 1", n)
			}

			// Update non-existent ID with expectedRevision -> ErrNotFound.
			missingPayload := basePayload
			missingPayload.ID = "does-not-exist"
			if _, err := h.SaveInsurancePolicy(ctx, planning.SaveInsurancePolicyRequest{
				Payload:          missingPayload,
				EffectiveAt:      "2026-02-02",
				ExpectedRevision: "1",
			}); !errors.Is(err, planning.ErrNotFound) {
				t.Fatalf("update missing err = %v, want ErrNotFound", err)
			}

			// 4. Guarded no-op returns exact current envelope without appending a revision.
			noopEnv, err := h.SaveInsurancePolicy(ctx, planning.SaveInsurancePolicyRequest{
				Payload:          basePayload,
				EffectiveAt:      "2026-02-01",
				ExpectedRevision: "1",
				ActorEntityID:    "entity:alex",
				SourceDocID:      "doc:dec-a",
				ProposalID:       "prop-1",
			})
			if err != nil {
				t.Fatalf("guarded no-op err: %v", err)
			}
			if !reflect.DeepEqual(noopEnv, rev1) {
				t.Fatalf("guarded no-op envelope mismatch:\ngot =%+v\nwant=%+v", noopEnv, rev1)
			}
			if n := countCollectionRows(t, st, "v1/insurancepolicyrev"); n != 1 {
				t.Fatalf("revision count after guarded no-op = %d, want 1", n)
			}

			// 5. Concurrent updates on revision "1": exactly one succeeds (rev "2"), one returns ErrRevisionConflict (0 extra revisions).
			var wg sync.WaitGroup
			start := make(chan struct{})
			type saveRes struct {
				env planning.VersionedEnvelope[planning.InsurancePolicy]
				err error
			}
			results := make([]saveRes, 2)
			for i := 0; i < 2; i++ {
				wg.Add(1)
				go func(idx int) {
					defer wg.Done()
					p := basePayload
					p.AnnualPremium = planning.USDFromCents(250000 + int64(idx)*1000)
					<-start
					env, err := h.SaveInsurancePolicy(ctx, planning.SaveInsurancePolicyRequest{
						Payload:          p,
						EffectiveAt:      "2026-03-01",
						ExpectedRevision: "1",
					})
					results[idx] = saveRes{env: env, err: err}
				}(i)
			}
			close(start)
			wg.Wait()

			var wins, conflicts int
			var rev2 planning.VersionedEnvelope[planning.InsurancePolicy]
			for _, r := range results {
				switch {
				case r.err == nil:
					wins++
					rev2 = r.env
				case errors.Is(r.err, planning.ErrRevisionConflict):
					conflicts++
				default:
					t.Fatalf("unexpected concurrent save error: %v", r.err)
				}
			}
			if wins != 1 || conflicts != 1 {
				t.Fatalf("concurrent updates: wins=%d conflicts=%d, want 1 and 1", wins, conflicts)
			}
			if rev2.Revision != "2" {
				t.Fatalf("winner revision = %q, want 2", rev2.Revision)
			}
			if n := countCollectionRows(t, st, "v1/insurancepolicyrev"); n != 2 {
				t.Fatalf("revision count after concurrent race = %d, want 2", n)
			}

			// Explicit stale expectedRevision on update -> ErrRevisionConflict, 0 revisions appended.
			stalePayload := rev2.Payload
			stalePayload.CoverageAmount = planning.USDFromCents(150000000)
			if _, err := h.SaveInsurancePolicy(ctx, planning.SaveInsurancePolicyRequest{
				Payload:          stalePayload,
				EffectiveAt:      "2026-03-05",
				ExpectedRevision: "1",
			}); !errors.Is(err, planning.ErrRevisionConflict) {
				t.Fatalf("stale update err = %v, want ErrRevisionConflict", err)
			}
			if n := countCollectionRows(t, st, "v1/insurancepolicyrev"); n != 2 {
				t.Fatalf("revision count after stale update = %d, want 2", n)
			}

			// 6. Add additional policies for exact conjunctive filter & ascending ID order tests.
			if _, err := h.SaveInsurancePolicy(ctx, planning.SaveInsurancePolicyRequest{
				Payload: planning.InsurancePolicy{
					ID:                "a-emp-life",
					Kind:              planning.InsurancePolicyTermLife,
					Carrier:           "Employer Group Life",
					PolicyNumber:      "GRP-200",
					EmployerSponsored: true,
					InsuredEntityID:   "alex",
					OwnerEntityID:     "alex",
					CoverageAmount:    planning.USDFromCents(50000000),
					Deductible:        planning.USDFromCents(0),
					AnnualPremium:     planning.USDFromCents(0),
					RenewalDate:       "2027-01-01",
					TermEndDate:       "2030-01-01",
				},
				EffectiveAt: "2026-02-01",
			}); err != nil {
				t.Fatalf("SaveInsurancePolicy(a-emp-life): %v", err)
			}
			if _, err := h.SaveInsurancePolicy(ctx, planning.SaveInsurancePolicyRequest{
				Payload: planning.InsurancePolicy{
					ID:                "m-umbrella",
					Kind:              planning.InsurancePolicyUmbrella,
					Carrier:           "Shield Mutual",
					PolicyNumber:      "UMB-300",
					EmployerSponsored: false,
					InsuredEntityID:   "trust-ilit",
					OwnerEntityID:     "trust-ilit",
					CoverageAmount:    planning.USDFromCents(200000000),
					Deductible:        planning.USDFromCents(100000),
					AnnualPremium:     planning.USDFromCents(45000),
					RenewalDate:       "2027-05-01",
				},
				EffectiveAt: "2026-02-01",
			}); err != nil {
				t.Fatalf("SaveInsurancePolicy(m-umbrella): %v", err)
			}

			all, err := h.ListInsurancePolicies(ctx, planning.ListInsurancePoliciesRequest{})
			if err != nil {
				t.Fatalf("ListInsurancePolicies(all): %v", err)
			}
			gotIDs := make([]string, len(all))
			for i, env := range all {
				gotIDs[i] = env.Payload.ID
			}
			wantIDs := []string{"a-emp-life", "m-umbrella", "term-life-1"}
			if !reflect.DeepEqual(gotIDs, wantIDs) {
				t.Fatalf("ListInsurancePolicies IDs = %v, want %v", gotIDs, wantIDs)
			}

			// Exact conjunctive filters.
			filterCases := []struct {
				name string
				req  planning.ListInsurancePoliciesRequest
				want []string
			}{
				{
					name: "kind_term_life",
					req:  planning.ListInsurancePoliciesRequest{Kind: planning.InsurancePolicyTermLife},
					want: []string{"a-emp-life", "term-life-1"},
				},
				{
					name: "kind_and_employer_true",
					req:  planning.ListInsurancePoliciesRequest{Kind: planning.InsurancePolicyTermLife, EmployerSponsored: boolPtr(true)},
					want: []string{"a-emp-life"},
				},
				{
					name: "kind_and_employer_false",
					req:  planning.ListInsurancePoliciesRequest{Kind: planning.InsurancePolicyTermLife, EmployerSponsored: boolPtr(false)},
					want: []string{"term-life-1"},
				},
				{
					name: "owner_trust",
					req:  planning.ListInsurancePoliciesRequest{OwnerEntityID: "trust-ilit"},
					want: []string{"m-umbrella", "term-life-1"},
				},
				{
					name: "insured_alex_owner_trust",
					req:  planning.ListInsurancePoliciesRequest{InsuredEntityID: "alex", OwnerEntityID: "trust-ilit"},
					want: []string{"term-life-1"},
				},
				{
					name: "conjunctive_no_match_non_nil",
					req:  planning.ListInsurancePoliciesRequest{Kind: planning.InsurancePolicyUmbrella, EmployerSponsored: boolPtr(true)},
					want: []string{},
				},
			}
			for _, tc := range filterCases {
				t.Run(tc.name, func(t *testing.T) {
					got, err := h.ListInsurancePolicies(ctx, tc.req)
					if err != nil {
						t.Fatalf("ListInsurancePolicies(%+v): %v", tc.req, err)
					}
					if got == nil {
						t.Fatal("expected non-nil empty slice")
					}
					ids := make([]string, len(got))
					for i, env := range got {
						ids[i] = env.Payload.ID
					}
					if !reflect.DeepEqual(ids, tc.want) {
						t.Fatalf("got IDs %v, want %v", ids, tc.want)
					}
				})
			}

			// 7. Archive: stale expectedRevision -> ErrRevisionConflict; valid -> tombstoned, removed from current, ID permanently reserved, history preserved.
			if _, err := h.ArchiveInsurancePolicy(ctx, planning.ArchiveInsurancePolicyRequest{
				ID:               "term-life-1",
				EffectiveAt:      "2026-04-01",
				ExpectedRevision: "1",
			}); !errors.Is(err, planning.ErrRevisionConflict) {
				t.Fatalf("stale archive err = %v, want ErrRevisionConflict", err)
			}
			tomb, err := h.ArchiveInsurancePolicy(ctx, planning.ArchiveInsurancePolicyRequest{
				ID:               "term-life-1",
				EffectiveAt:      "2026-04-01",
				ExpectedRevision: "2",
				ActorEntityID:    "entity:alex",
			})
			if err != nil {
				t.Fatalf("ArchiveInsurancePolicy: %v", err)
			}
			if tomb.Revision != "3" || tomb.Status != planning.EnvelopeStatusTombstoned {
				t.Fatalf("unexpected tombstone envelope: %+v", tomb)
			}
			if _, err := h.GetInsurancePolicy(ctx, "term-life-1"); !errors.Is(err, planning.ErrNotFound) {
				t.Fatalf("GetInsurancePolicy(archived) err = %v, want ErrNotFound", err)
			}
			afterArchive, err := h.ListInsurancePolicies(ctx, planning.ListInsurancePoliciesRequest{})
			if err != nil || len(afterArchive) != 2 {
				t.Fatalf("ListInsurancePolicies after archive = (%d, %v), want 2", len(afterArchive), err)
			}
			// Re-creating archived ID fails with ErrAlreadyExists (permanent ID reservation).
			if _, err := h.SaveInsurancePolicy(ctx, planning.SaveInsurancePolicyRequest{
				Payload:     basePayload,
				EffectiveAt: "2026-05-01",
			}); !errors.Is(err, planning.ErrAlreadyExists) {
				t.Fatalf("recreate archived ID err = %v, want ErrAlreadyExists", err)
			}
			// Archiving already archived ID fails with ErrNotFound.
			if _, err := h.ArchiveInsurancePolicy(ctx, planning.ArchiveInsurancePolicyRequest{
				ID:               "term-life-1",
				EffectiveAt:      "2026-05-01",
				ExpectedRevision: "3",
			}); !errors.Is(err, planning.ErrNotFound) {
				t.Fatalf("re-archive err = %v, want ErrNotFound", err)
			}
			// History preserves all 3 revisions of term-life-1 (+ 2 revisions for the other 2 policies = 5 total).
			if n := countCollectionRows(t, st, "v1/insurancepolicy"); n != 2 {
				t.Fatalf("current rows = %d, want 2", n)
			}
			if n := countCollectionRows(t, st, "v1/insurancepolicyrev"); n != 5 {
				t.Fatalf("revision rows = %d, want 5", n)
			}

			// Verify storage.VerifyReader passes on the final database with active, superseded, and tombstoned policies.
			if err := st.View(ctx, func(r household.Reader) error {
				_, issues, err := storage.VerifyReader(r, storage.Version)
				if err != nil {
					return err
				}
				if len(issues) != 0 {
					t.Fatalf("storage.VerifyReader returned issues: %+v", issues)
				}
				return nil
			}); err != nil {
				t.Fatalf("storage.VerifyReader: %v", err)
			}
		})
	}
}

func TestInsurancePolicyCrossDomainValidationAtomicity(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			h, st := openInsurancePolicyTestHousehold(t, backend)

			// Seed active & archived entities of every kind.
			seedInsuranceEntity(t, h, "alex", planning.HouseholdEntityPerson, "Alex Rivera")
			seedInsuranceEntity(t, h, "sam", planning.HouseholdEntityPerson, "Sam Rivera")
			seedInsuranceEntity(t, h, "trust-1", planning.HouseholdEntityTrust, "Rivera Trust")
			seedInsuranceEntity(t, h, "llc-1", planning.HouseholdEntityLLC, "Rivera LLC")
			seedInsuranceEntity(t, h, "estate-1", planning.HouseholdEntityEstate, "Rivera Estate")
			archEnt := seedInsuranceEntity(t, h, "old-person", planning.HouseholdEntityPerson, "Former Insured")
			if _, err := h.ArchiveHouseholdEntity(ctx, planning.ArchiveHouseholdEntityRequest{
				ID:               "old-person",
				EffectiveAt:      "2026-01-20",
				ExpectedRevision: archEnt.Revision,
			}); err != nil {
				t.Fatalf("ArchiveHouseholdEntity(old-person): %v", err)
			}

			// Seed active & archived native assets for all 4 valid linkedAssetRef prefixes:
			// property:<id>, other:<id>, account:<id>, grant:<id>.
			if _, err := h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{
				Property: planning.RealEstateProperty{
					ID:                        "home-active",
					Name:                      "Main Home",
					Kind:                      "primary_residence",
					Owner:                     "Alex",
					PurchaseDate:              "2022-01-01",
					PurchasePrice:             planning.USDFromCents(50000000),
					PrimaryResidenceStartDate: "2022-01-01",
					PrimaryResidenceEndDate:   "2026-06-01",
				},
			}); err != nil {
				t.Fatalf("SaveRealEstateProperty(active): %v", err)
			}
			propArch, err := h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{
				Property: planning.RealEstateProperty{
					ID:                        "home-arch",
					Name:                      "Sold Home",
					Kind:                      "primary_residence",
					Owner:                     "Alex",
					PurchaseDate:              "2020-01-01",
					PurchasePrice:             planning.USDFromCents(30000000),
					PrimaryResidenceStartDate: "2020-01-01",
					PrimaryResidenceEndDate:   "2025-01-01",
				},
			})
			if err != nil {
				t.Fatalf("SaveRealEstateProperty(arch): %v", err)
			}
			if _, err := h.ArchiveRealEstateProperty(ctx, "home-arch", propArch.Revision); err != nil {
				t.Fatalf("ArchiveRealEstateProperty: %v", err)
			}

			if _, err := h.SaveOtherAsset(ctx, planning.SaveOtherAssetRequest{
				Payload: planning.OtherAsset{
					ID:   "boat-active",
					Kind: planning.OtherAssetCollectible,
					Name: "Sailboat",
				},
				EffectiveAt: "2026-01-15",
			}); err != nil {
				t.Fatalf("SaveOtherAsset(active): %v", err)
			}
			otherArch, err := h.SaveOtherAsset(ctx, planning.SaveOtherAssetRequest{
				Payload: planning.OtherAsset{
					ID:   "boat-arch",
					Kind: planning.OtherAssetCollectible,
					Name: "Sold Boat",
				},
				EffectiveAt: "2026-01-15",
			})
			if err != nil {
				t.Fatalf("SaveOtherAsset(arch): %v", err)
			}
			if _, err := h.ArchiveOtherAsset(ctx, planning.ArchiveOtherAssetRequest{
				ID:               "boat-arch",
				EffectiveAt:      "2026-01-20",
				ExpectedRevision: otherArch.Revision,
			}); err != nil {
				t.Fatalf("ArchiveOtherAsset: %v", err)
			}

			if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
				Account: planning.InvestmentAccount{
					ID:          "acct-active",
					Name:        "Taxable Brokerage",
					Kind:        "brokerage",
					Institution: "Vanguard",
					Owners:      []string{"Alex"},
				},
			}); err != nil {
				t.Fatalf("SaveInvestmentAccount(active): %v", err)
			}
			acctArch, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
				Account: planning.InvestmentAccount{
					ID:          "acct-arch",
					Name:        "Closed Brokerage",
					Kind:        "brokerage",
					Institution: "Vanguard",
					Owners:      []string{"Alex"},
				},
			})
			if err != nil {
				t.Fatalf("SaveInvestmentAccount(arch): %v", err)
			}
			if _, err := h.ArchiveInvestmentAccount(ctx, "acct-arch", acctArch.Revision); err != nil {
				t.Fatalf("ArchiveInvestmentAccount: %v", err)
			}

			if _, err := h.SaveEquityGrant(ctx, planning.SaveEquityGrantRequest{
				Grant: planning.EquityGrant{
					ID:          "grant-active",
					Symbol:      "ACME",
					Kind:        "rsu",
					Owner:       "Alex",
					GrantDate:   "2025-01-15",
					TotalShares: planning.WholeShares(100),
					VestingSchedule: []planning.EquityVestTranche{
						{ID: "tranche-1", VestDate: "2027-01-15", Shares: planning.WholeShares(100)},
					},
				},
			}); err != nil {
				t.Fatalf("SaveEquityGrant(active): %v", err)
			}
			grantArch, err := h.SaveEquityGrant(ctx, planning.SaveEquityGrantRequest{
				Grant: planning.EquityGrant{
					ID:          "grant-arch",
					Symbol:      "ACME",
					Kind:        "rsu",
					Owner:       "Alex",
					GrantDate:   "2024-01-15",
					TotalShares: planning.WholeShares(50),
					VestingSchedule: []planning.EquityVestTranche{
						{ID: "tranche-1", VestDate: "2026-01-15", Shares: planning.WholeShares(50)},
					},
				},
			})
			if err != nil {
				t.Fatalf("SaveEquityGrant(arch): %v", err)
			}
			if _, err := h.ArchiveEquityGrant(ctx, "grant-arch", grantArch.Revision); err != nil {
				t.Fatalf("ArchiveEquityGrant: %v", err)
			}

			// Seed Budget entries: 4 recurring expenses, 1 one-time expense, 1 recurring income, 1 card statement.
			for _, e := range []planning.Entry{
				{ID: "exp-weekly", Name: "Weekly Premium", Kind: planning.Expense, Frequency: planning.Weekly, StartDate: "2026-01-01", Amount: planning.USDFromCents(5000)},
				{ID: "exp-monthly", Name: "Monthly Premium", Kind: planning.Expense, Frequency: planning.Monthly, StartDate: "2026-01-01", Amount: planning.USDFromCents(20000)},
				{ID: "exp-quarterly", Name: "Quarterly Premium", Kind: planning.Expense, Frequency: planning.Quarterly, StartDate: "2026-01-01", Amount: planning.USDFromCents(60000)},
				{ID: "exp-annual", Name: "Annual Premium", Kind: planning.Expense, Frequency: planning.Annual, StartDate: "2026-01-01", Amount: planning.USDFromCents(240000)},
				{ID: "exp-once", Name: "One-Time Fee", Kind: planning.Expense, Frequency: planning.Once, StartDate: "2026-01-15", Amount: planning.USDFromCents(10000)},
				{ID: "inc-monthly", Name: "Salary", Kind: planning.Income, Frequency: planning.Monthly, StartDate: "2026-01-01", Amount: planning.USDFromCents(1000000)},
			} {
				if _, err := h.SaveEntry(ctx, e, ""); err != nil {
					t.Fatalf("SaveEntry(%s): %v", e.ID, err)
				}
			}
			if _, err := h.SaveCard(ctx, planning.SaveCardRequest{
				ID: "visa", Name: "Visa", ClosingDay: 20, PaymentDay: 15,
			}); err != nil {
				t.Fatalf("SaveCard: %v", err)
			}
			stmt, err := h.SaveCardStatement(ctx, planning.SaveCardStatementRequest{
				CardID: "visa", PaymentMonth: "2026-02", Amount: planning.USDFromCents(12345),
			})
			if err != nil {
				t.Fatalf("SaveCardStatement: %v", err)
			}

			// Seed active & archived C2 DocumentRefs.
			seedInsuranceDoc(t, h, "doc-active")
			docArch := seedInsuranceDoc(t, h, "doc-arch")
			if _, err := h.ArchiveDocumentRef(ctx, planning.ArchiveDocumentRefRequest{
				ID:               "doc-arch",
				EffectiveAt:      "2026-01-20",
				ExpectedRevision: docArch.Revision,
			}); err != nil {
				t.Fatalf("ArchiveDocumentRef: %v", err)
			}

			validBase := func() planning.InsurancePolicy {
				return planning.InsurancePolicy{
					ID:                "test-pol",
					Kind:              planning.InsurancePolicyTermLife,
					Carrier:           "Acme Life",
					PolicyNumber:      "P-001",
					EmployerSponsored: false,
					InsuredEntityID:   "alex",
					OwnerEntityID:     "trust-1",
					CoverageAmount:    planning.USDFromCents(50000000),
					Deductible:        planning.USDFromCents(0),
					AnnualPremium:     planning.USDFromCents(120000),
					RenewalDate:       "2027-01-01",
					TermEndDate:       "2040-01-01",
				}
			}

			// All invalid cross-domain reference cases must fail atomically with exact JSON Pointer and 0 mutations.
			invalidCases := []struct {
				name    string
				mutate  func(*planning.InsurancePolicy)
				wantPtr string
			}{
				{
					name:    "missing_insured_entity",
					mutate:  func(p *planning.InsurancePolicy) { p.InsuredEntityID = "missing-ent" },
					wantPtr: "/payload/insuredEntityId",
				},
				{
					name:    "archived_insured_entity",
					mutate:  func(p *planning.InsurancePolicy) { p.InsuredEntityID = "old-person" },
					wantPtr: "/payload/insuredEntityId",
				},
				{
					name: "non_person_insured_term_life",
					mutate: func(p *planning.InsurancePolicy) {
						p.Kind = planning.InsurancePolicyTermLife
						p.InsuredEntityID = "trust-1"
					},
					wantPtr: "/payload/insuredEntityId",
				},
				{
					name: "non_person_insured_perm_life",
					mutate: func(p *planning.InsurancePolicy) {
						p.Kind = planning.InsurancePolicyPermLife
						p.TermEndDate = ""
						p.InsuredEntityID = "llc-1"
					},
					wantPtr: "/payload/insuredEntityId",
				},
				{
					name: "non_person_insured_disability",
					mutate: func(p *planning.InsurancePolicy) {
						p.Kind = planning.InsurancePolicyDisability
						p.TermEndDate = ""
						p.InsuredEntityID = "estate-1"
					},
					wantPtr: "/payload/insuredEntityId",
				},
				{
					name: "non_person_insured_ltc",
					mutate: func(p *planning.InsurancePolicy) {
						p.Kind = planning.InsurancePolicyLTC
						p.TermEndDate = ""
						p.InsuredEntityID = "trust-1"
					},
					wantPtr: "/payload/insuredEntityId",
				},
				{
					name:    "missing_owner_entity",
					mutate:  func(p *planning.InsurancePolicy) { p.OwnerEntityID = "missing-owner" },
					wantPtr: "/payload/ownerEntityId",
				},
				{
					name:    "archived_owner_entity",
					mutate:  func(p *planning.InsurancePolicy) { p.OwnerEntityID = "old-person" },
					wantPtr: "/payload/ownerEntityId",
				},
				{
					name: "missing_primary_beneficiary_preserves_caller_index",
					mutate: func(p *planning.InsurancePolicy) {
						// Unsorted caller order: "zeta-missing" at index 0, "alex" at index 1.
						p.Beneficiaries = &planning.PolicyBeneficiaries{
							Primary: []planning.PolicyBeneficiaryShare{
								{EntityID: "zeta-missing", Bps: 5000},
								{EntityID: "alex", Bps: 5000},
							},
						}
					},
					wantPtr: "/payload/beneficiaries/primary/0/entityId",
				},
				{
					name: "archived_contingent_beneficiary_preserves_caller_index",
					mutate: func(p *planning.InsurancePolicy) {
						p.Beneficiaries = &planning.PolicyBeneficiaries{
							Primary: []planning.PolicyBeneficiaryShare{
								{EntityID: "sam", Bps: 10000},
							},
							Contingent: []planning.PolicyBeneficiaryShare{
								{EntityID: "trust-1", Bps: 5000},
								{EntityID: "old-person", Bps: 5000},
							},
						}
					},
					wantPtr: "/payload/beneficiaries/contingent/1/entityId",
				},
				{
					name:    "missing_linked_property",
					mutate:  func(p *planning.InsurancePolicy) { p.LinkedAssetRef = "property:no-such-home" },
					wantPtr: "/payload/linkedAssetRef",
				},
				{
					name:    "archived_linked_property",
					mutate:  func(p *planning.InsurancePolicy) { p.LinkedAssetRef = "property:home-arch" },
					wantPtr: "/payload/linkedAssetRef",
				},
				{
					name:    "missing_linked_other",
					mutate:  func(p *planning.InsurancePolicy) { p.LinkedAssetRef = "other:no-such-boat" },
					wantPtr: "/payload/linkedAssetRef",
				},
				{
					name:    "archived_linked_other",
					mutate:  func(p *planning.InsurancePolicy) { p.LinkedAssetRef = "other:boat-arch" },
					wantPtr: "/payload/linkedAssetRef",
				},
				{
					name:    "missing_linked_account",
					mutate:  func(p *planning.InsurancePolicy) { p.LinkedAssetRef = "account:no-such-acct" },
					wantPtr: "/payload/linkedAssetRef",
				},
				{
					name:    "archived_linked_account",
					mutate:  func(p *planning.InsurancePolicy) { p.LinkedAssetRef = "account:acct-arch" },
					wantPtr: "/payload/linkedAssetRef",
				},
				{
					name:    "missing_linked_grant",
					mutate:  func(p *planning.InsurancePolicy) { p.LinkedAssetRef = "grant:no-such-grant" },
					wantPtr: "/payload/linkedAssetRef",
				},
				{
					name:    "archived_linked_grant",
					mutate:  func(p *planning.InsurancePolicy) { p.LinkedAssetRef = "grant:grant-arch" },
					wantPtr: "/payload/linkedAssetRef",
				},
				{
					name:    "missing_linked_expense",
					mutate:  func(p *planning.InsurancePolicy) { p.LinkedExpenseID = "no-such-bill" },
					wantPtr: "/payload/linkedExpenseId",
				},
				{
					name:    "income_linked_expense",
					mutate:  func(p *planning.InsurancePolicy) { p.LinkedExpenseID = "inc-monthly" },
					wantPtr: "/payload/linkedExpenseId",
				},
				{
					name:    "once_linked_expense",
					mutate:  func(p *planning.InsurancePolicy) { p.LinkedExpenseID = "exp-once" },
					wantPtr: "/payload/linkedExpenseId",
				},
				{
					name:    "card_statement_linked_expense",
					mutate:  func(p *planning.InsurancePolicy) { p.LinkedExpenseID = stmt.ID },
					wantPtr: "/payload/linkedExpenseId",
				},
				{
					name:    "internal_budget_key_linked_expense",
					mutate:  func(p *planning.InsurancePolicy) { p.LinkedExpenseID = "@cash" },
					wantPtr: "/payload/linkedExpenseId",
				},
				{
					name: "missing_doc_ref_preserves_caller_index",
					mutate: func(p *planning.InsurancePolicy) {
						p.DocumentRefIDs = []string{"doc-active", "doc-missing"}
					},
					wantPtr: "/payload/documentRefIds/1",
				},
				{
					name: "archived_doc_ref_preserves_caller_index",
					mutate: func(p *planning.InsurancePolicy) {
						// Unsorted: doc-arch at caller index 0, doc-active at caller index 1.
						p.DocumentRefIDs = []string{"doc-arch", "doc-active"}
					},
					wantPtr: "/payload/documentRefIds/0",
				},
			}

			for _, tc := range invalidCases {
				t.Run(tc.name, func(t *testing.T) {
					p := validBase()
					tc.mutate(&p)
					_, err := h.SaveInsurancePolicy(ctx, planning.SaveInsurancePolicyRequest{
						Payload:     p,
						EffectiveAt: "2026-02-01",
					})
					assertOwnershipInvalidPointer(t, err, tc.wantPtr)
					if n := countCollectionRows(t, st, "v1/insurancepolicy"); n != 0 {
						t.Fatalf("failed save mutated v1/insurancepolicy: count=%d", n)
					}
					if n := countCollectionRows(t, st, "v1/insurancepolicyrev"); n != 0 {
						t.Fatalf("failed save mutated v1/insurancepolicyrev: count=%d", n)
					}
				})
			}

			// Verify all valid combinations succeed:
			// - umbrella/home/auto insured by trust/llc/estate
			// - all 4 active native linkedAssetRef prefixes
			// - all 4 recurring expense frequencies (weekly, monthly, quarterly, annual)
			validCombos := []planning.InsurancePolicy{
				{
					ID: "home-trust", Kind: planning.InsurancePolicyHome, Carrier: "HomeCo", PolicyNumber: "H-1",
					InsuredEntityID: "trust-1", OwnerEntityID: "trust-1",
					LinkedAssetRef: "property:home-active", LinkedExpenseID: "exp-weekly",
					CoverageAmount: planning.USDFromCents(60000000), Deductible: planning.USDFromCents(250000), AnnualPremium: planning.USDFromCents(260000),
					RenewalDate: "2027-01-01", DocumentRefIDs: []string{"doc-active"},
				},
				{
					ID: "auto-llc", Kind: planning.InsurancePolicyAuto, Carrier: "AutoCo", PolicyNumber: "A-1",
					InsuredEntityID: "llc-1", OwnerEntityID: "llc-1",
					LinkedAssetRef: "other:boat-active", LinkedExpenseID: "exp-monthly",
					CoverageAmount: planning.USDFromCents(50000000), Deductible: planning.USDFromCents(100000), AnnualPremium: planning.USDFromCents(240000),
					RenewalDate: "2027-01-01",
				},
				{
					ID: "umbrella-estate", Kind: planning.InsurancePolicyUmbrella, Carrier: "UmbCo", PolicyNumber: "U-1",
					InsuredEntityID: "estate-1", OwnerEntityID: "alex",
					LinkedAssetRef: "account:acct-active", LinkedExpenseID: "exp-quarterly",
					CoverageAmount: planning.USDFromCents(200000000), Deductible: planning.USDFromCents(0), AnnualPremium: planning.USDFromCents(240000),
					RenewalDate: "2027-01-01",
				},
				{
					ID: "disability-person", Kind: planning.InsurancePolicyDisability, Carrier: "DisCo", PolicyNumber: "D-1",
					EmployerSponsored: true, InsuredEntityID: "alex", OwnerEntityID: "alex",
					LinkedAssetRef: "grant:grant-active", LinkedExpenseID: "exp-annual",
					CoverageAmount: planning.USDFromCents(9600000), Deductible: planning.USDFromCents(0), AnnualPremium: planning.USDFromCents(0),
					RenewalDate: "2027-01-01",
				},
			}
			for _, p := range validCombos {
				if _, err := h.SaveInsurancePolicy(ctx, planning.SaveInsurancePolicyRequest{
					Payload:     p,
					EffectiveAt: "2026-02-01",
				}); err != nil {
					t.Fatalf("SaveInsurancePolicy(%s) failed unexpectedly: %v", p.ID, err)
				}
			}
		})
	}
}

func TestInsurancePolicyFutureSchemaFailClosed(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			h, st := openInsurancePolicyTestHousehold(t, backend)
			seedInsuranceEntity(t, h, "alex", planning.HouseholdEntityPerson, "Alex Rivera")

			rowBytes := makeRawOwnershipEnvelopeRow(t, 99, 1, `{"id":"future-pol","kind":"umbrella","carrier":"FutureCo","policyNumber":"F-99","employerSponsored":false,"insuredEntityId":"alex","ownerEntityId":"alex","coverageAmount":"$1,000,000.00","deductible":"$0.00","annualPremium":"$500.00","renewalDate":"2027-01-01"}`)
			if err := st.Update(ctx, func(w household.Writer) error {
				return w.Put(storage.K("insurancepolicy", "future-pol"), rowBytes)
			}); err != nil {
				t.Fatalf("inject future insurance policy: %v", err)
			}

			if _, err := h.GetInsurancePolicy(ctx, "future-pol"); !errors.Is(err, planning.ErrUnsupportedSchemaVersion) {
				t.Fatalf("GetInsurancePolicy(v99) err = %v, want ErrUnsupportedSchemaVersion", err)
			}
			if _, err := h.ListInsurancePolicies(ctx, planning.ListInsurancePoliciesRequest{}); !errors.Is(err, planning.ErrUnsupportedSchemaVersion) {
				t.Fatalf("ListInsurancePolicies(v99) err = %v, want ErrUnsupportedSchemaVersion", err)
			}
			if _, err := h.SaveInsurancePolicy(ctx, planning.SaveInsurancePolicyRequest{
				Payload: planning.InsurancePolicy{
					ID:              "future-pol",
					Kind:            planning.InsurancePolicyUmbrella,
					Carrier:         "FutureCo",
					PolicyNumber:    "F-99",
					InsuredEntityID: "alex",
					OwnerEntityID:   "alex",
					CoverageAmount:  planning.USDFromCents(100000000),
					Deductible:      planning.USDFromCents(0),
					AnnualPremium:   planning.USDFromCents(50000),
					RenewalDate:     "2027-01-01",
				},
				EffectiveAt:      "2026-06-01",
				ExpectedRevision: "1",
			}); !errors.Is(err, planning.ErrUnsupportedSchemaVersion) {
				t.Fatalf("SaveInsurancePolicy(v99) err = %v, want ErrUnsupportedSchemaVersion", err)
			}
			if _, err := h.ArchiveInsurancePolicy(ctx, planning.ArchiveInsurancePolicyRequest{
				ID:               "future-pol",
				EffectiveAt:      "2026-06-01",
				ExpectedRevision: "1",
			}); !errors.Is(err, planning.ErrUnsupportedSchemaVersion) {
				t.Fatalf("ArchiveInsurancePolicy(v99) err = %v, want ErrUnsupportedSchemaVersion", err)
			}
		})
	}
}

// TestInsurancePolicyCaseR5ZeroDeltaReplay verifies Case R-5: saving, editing,
// and archiving InsurancePolicy records linked to Budget recurring expenses
// produces an exact $0.00 (0-cent) delta across BudgetMonth, CashCalendar,
// Review, and SavedForecast.
func TestInsurancePolicyCaseR5ZeroDeltaReplay(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			h, _ := openInsurancePolicyTestHousehold(t, backend)

			// Seed Case R-5 baseline: $1,000.07 opening cash, term-prem annual bill ($2,400.00),
			// monthly salary ($6,000.00), Invest scenario linked to Budget cash, and person entity.
			if _, err := h.SetOpeningCash(ctx, "2026-05-01", planning.USDFromCents(100007), ""); err != nil {
				t.Fatalf("SetOpeningCash: %v", err)
			}
			if _, err := h.SaveEntry(ctx, planning.Entry{
				ID:        "term-prem",
				Name:      "Term Life Annual Premium",
				Kind:      planning.Expense,
				Frequency: planning.Annual,
				StartDate: "2026-05-15",
				Amount:    planning.USDFromCents(240000),
			}, ""); err != nil {
				t.Fatalf("SaveEntry(term-prem): %v", err)
			}
			if _, err := h.SaveEntry(ctx, planning.Entry{
				ID:        "salary",
				Name:      "Monthly Salary",
				Kind:      planning.Income,
				Frequency: planning.Monthly,
				StartDate: "2026-05-01",
				Amount:    planning.USDFromCents(600000),
			}, ""); err != nil {
				t.Fatalf("SaveEntry(salary): %v", err)
			}
			scenInfo, err := h.CreateScenarioDocument(ctx, "baseline", []byte(examples.Plan))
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
			seedInsuranceEntity(t, h, "alex", planning.HouseholdEntityPerson, "Alex Rivera")

			type replaySnapshot struct {
				budgetMay planning.BudgetMonth
				budgetJun planning.BudgetMonth
				calendar  planning.CashCalendar
				review    planning.Review
				forecast  []planning.MonthBalance
			}
			capture := func(label string) replaySnapshot {
				t.Helper()
				bmMay, err := h.MonthlyBudget(ctx, "2026-05")
				if err != nil {
					t.Fatalf("%s MonthlyBudget(2026-05): %v", label, err)
				}
				bmJun, err := h.MonthlyBudget(ctx, "2026-06")
				if err != nil {
					t.Fatalf("%s MonthlyBudget(2026-06): %v", label, err)
				}
				cal, err := h.CashCalendar(ctx, planning.CashCalendarPeriod{
					Month:        "2026-05",
					ThroughMonth: "2026-06",
					ReserveFloor: planning.USDFromCents(50000),
				})
				if err != nil {
					t.Fatalf("%s CashCalendar: %v", label, err)
				}
				rev, err := h.Review(ctx, "baseline", "2026-05-31")
				if err != nil {
					t.Fatalf("%s Review: %v", label, err)
				}
				fc, err := h.Forecast(ctx, "baseline", 12)
				if err != nil {
					t.Fatalf("%s Forecast: %v", label, err)
				}
				return replaySnapshot{
					budgetMay: bmMay,
					budgetJun: bmJun,
					calendar:  cal,
					review:    rev,
					forecast:  fc,
				}
			}
			assertZeroDelta := func(stage string, before, after replaySnapshot) {
				t.Helper()
				if !reflect.DeepEqual(before.budgetMay, after.budgetMay) {
					t.Fatalf("%s BudgetMonth(2026-05) diverged:\nbefore=%+v\nafter =%+v", stage, before.budgetMay, after.budgetMay)
				}
				if !reflect.DeepEqual(before.budgetJun, after.budgetJun) {
					t.Fatalf("%s BudgetMonth(2026-06) diverged:\nbefore=%+v\nafter =%+v", stage, before.budgetJun, after.budgetJun)
				}
				if !reflect.DeepEqual(before.calendar, after.calendar) {
					t.Fatalf("%s CashCalendar diverged:\nbefore=%+v\nafter =%+v", stage, before.calendar, after.calendar)
				}
				if !reflect.DeepEqual(before.review, after.review) {
					t.Fatalf("%s Review diverged:\nbefore=%+v\nafter =%+v", stage, before.review, after.review)
				}
				if !reflect.DeepEqual(before.forecast, after.forecast) {
					t.Fatalf("%s SavedForecast diverged:\nbefore=%+v\nafter =%+v", stage, before.forecast, after.forecast)
				}
			}

			before := capture("baseline")

			// 1. Save linked policy (linkedExpenseId: "term-prem", annualPremium: $2,400.00).
			pol1, err := h.SaveInsurancePolicy(ctx, planning.SaveInsurancePolicyRequest{
				Payload: planning.InsurancePolicy{
					ID:                "term-port",
					Kind:              planning.InsurancePolicyTermLife,
					Carrier:           "Acme Life",
					PolicyNumber:      "TL-500",
					EmployerSponsored: false,
					InsuredEntityID:   "alex",
					OwnerEntityID:     "alex",
					LinkedExpenseID:   "term-prem",
					CoverageAmount:    planning.USDFromCents(100000000),
					Deductible:        planning.USDFromCents(0),
					AnnualPremium:     planning.USDFromCents(240000),
					RenewalDate:       "2027-05-15",
					TermEndDate:       "2046-05-15",
				},
				EffectiveAt: "2026-05-01",
			})
			if err != nil {
				t.Fatalf("SaveInsurancePolicy(term-port): %v", err)
			}
			assertZeroDelta("after_save", before, capture("after_save"))

			// 2. Edit linked policy premium & coverage.
			edited := pol1.Payload
			edited.AnnualPremium = planning.USDFromCents(360000)
			edited.CoverageAmount = planning.USDFromCents(150000000)
			pol2, err := h.SaveInsurancePolicy(ctx, planning.SaveInsurancePolicyRequest{
				Payload:          edited,
				EffectiveAt:      "2026-05-10",
				ExpectedRevision: pol1.Revision,
			})
			if err != nil {
				t.Fatalf("SaveInsurancePolicy edit: %v", err)
			}
			assertZeroDelta("after_edit", before, capture("after_edit"))

			// 3. Archive linked policy.
			if _, err := h.ArchiveInsurancePolicy(ctx, planning.ArchiveInsurancePolicyRequest{
				ID:               "term-port",
				EffectiveAt:      "2026-05-20",
				ExpectedRevision: pol2.Revision,
			}); err != nil {
				t.Fatalf("ArchiveInsurancePolicy: %v", err)
			}
			assertZeroDelta("after_archive", before, capture("after_archive"))
		})
	}
}

func TestInsurancePolicyOwnershipAuditIntegrationSummary(t *testing.T) {
	// Smoke check that policy:<id> ref helper matches C1 formatting.
	p := planning.InsurancePolicy{ID: "term-1"}
	ref, err := p.Ref()
	if err != nil || ref != "policy:term-1" {
		t.Fatalf("Ref() = (%q, %v), want policy:term-1", ref, err)
	}
	if !strings.HasPrefix(string(ref), "policy:") {
		t.Fatalf("unexpected ref %q", ref)
	}
}
