package planning_test

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/storage"
	"github.com/KameronKales/planfi-cli/planning"
)

func seedOwnershipNativeAssets(t *testing.T, ctx context.Context, h *planning.Household) {
	t.Helper()

	// Active investment accounts, including a legacy ID needing AssetRef percent-escaping.
	accounts := []planning.InvestmentAccount{
		{
			ID:          "ira-alex",
			Name:        "Alex Traditional IRA",
			Owners:      []string{"Legacy Alex Label"},
			Institution: "Example Custody",
			Kind:        "traditional-ira",
			AsOf:        "2026-06-01",
			Balance:     planning.KnownBalance(planning.USDFromCents(12500000)),
		},
		{
			ID:          "joint-broker",
			Name:        "Family Joint Brokerage",
			Owners:      []string{"Legacy Alex Label", "Legacy Ren Label"},
			Institution: "Example Custody",
			Kind:        "brokerage",
			AsOf:        "2026-06-01",
			Balance:     planning.KnownBalance(planning.USDFromCents(25000000)),
		},
		{
			ID:          "A:B 1",
			Name:        "Legacy Escaped Account",
			Owners:      []string{"Legacy Escaped Label"},
			Institution: "Example Custody",
			Kind:        "brokerage",
			AsOf:        "2026-06-01",
			Balance:     planning.KnownBalance(planning.USDFromCents(0)),
		},
		{
			ID:          "old-acct",
			Name:        "Closed Account",
			Owners:      []string{"Legacy Alex Label"},
			Institution: "Example Custody",
			Kind:        "brokerage",
			AsOf:        "2026-01-01",
			Balance:     planning.KnownBalance(planning.USDFromCents(0)),
		},
	}
	for _, acct := range accounts {
		saved, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{Account: acct})
		if err != nil {
			t.Fatalf("SaveInvestmentAccount(%s): %v", acct.ID, err)
		}
		if acct.ID == "old-acct" {
			if _, err := h.ArchiveInvestmentAccount(ctx, acct.ID, saved.Revision); err != nil {
				t.Fatalf("ArchiveInvestmentAccount(%s): %v", acct.ID, err)
			}
		}
	}

	// Active and archived real estate properties.
	props := []planning.RealEstateProperty{
		{
			ID:                        "home",
			Name:                      "Primary Residence",
			Kind:                      "primary_residence",
			Owner:                     "Legacy Joint Label",
			PurchaseDate:              "2020-05-01",
			PurchasePrice:             planning.USDFromCents(65000000),
			PrimaryResidenceStartDate: "2020-05-01",
			PrimaryResidenceEndDate:   "2026-06-01",
		},
		{
			ID:                        "old-home",
			Name:                      "Sold Residence",
			Kind:                      "primary_residence",
			Owner:                     "Legacy Alex Label",
			PurchaseDate:              "2015-05-01",
			PurchasePrice:             planning.USDFromCents(35000000),
			PrimaryResidenceStartDate: "2015-05-01",
			PrimaryResidenceEndDate:   "2020-05-01",
		},
	}
	for _, prop := range props {
		saved, err := h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{Property: prop})
		if err != nil {
			t.Fatalf("SaveRealEstateProperty(%s): %v", prop.ID, err)
		}
		if prop.ID == "old-home" {
			if _, err := h.ArchiveRealEstateProperty(ctx, prop.ID, saved.Revision); err != nil {
				t.Fatalf("ArchiveRealEstateProperty(%s): %v", prop.ID, err)
			}
		}
	}

	// Active and archived equity grants.
	shares100, err := planning.ParseShareQuantity("100")
	if err != nil {
		t.Fatalf("ParseShareQuantity: %v", err)
	}
	grants := []planning.EquityGrant{
		{
			ID:          "rsu-2026",
			Kind:        "rsu",
			Symbol:      "ACME",
			Owner:       "Legacy Alex Label",
			GrantDate:   "2025-01-15",
			TotalShares: shares100,
			VestingSchedule: []planning.EquityVestTranche{
				{ID: "t1", VestDate: "2026-01-15", Shares: shares100},
			},
		},
		{
			ID:          "old-grant",
			Kind:        "rsu",
			Symbol:      "ACME",
			Owner:       "Legacy Alex Label",
			GrantDate:   "2022-01-15",
			TotalShares: shares100,
			VestingSchedule: []planning.EquityVestTranche{
				{ID: "t1", VestDate: "2023-01-15", Shares: shares100},
			},
		},
	}
	for _, g := range grants {
		saved, err := h.SaveEquityGrant(ctx, planning.SaveEquityGrantRequest{Grant: g})
		if err != nil {
			t.Fatalf("SaveEquityGrant(%s): %v", g.ID, err)
		}
		if g.ID == "old-grant" {
			if _, err := h.ArchiveEquityGrant(ctx, g.ID, saved.Revision); err != nil {
				t.Fatalf("ArchiveEquityGrant(%s): %v", g.ID, err)
			}
		}
	}
}

func TestOwnershipEdgeCRUDAndNativeResolution(t *testing.T) {
	ctx := t.Context()
	for _, backend := range ownershipTestBackends() {
		t.Run(backend.name, func(t *testing.T) {
			h, st := backend.open(t)
			seedFamilyEntities(t, ctx, h)
			seedOwnershipNativeAssets(t, ctx, h)

			// Empty list returns non-nil empty slice.
			initial, err := h.ListOwnershipEdges(ctx)
			if err != nil || initial == nil || len(initial) != 0 {
				t.Fatalf("initial ListOwnershipEdges = (%v, %v), want non-nil empty slice", initial, err)
			}

			// Create edges across all 5 asset kinds in non-sorted insertion order,
			// covering native targets, legacy escaped IDs, declared assets (policy/other),
			// URI-like opaque external IDs, all title kinds, and unresolved doc: provenance.
			edges := []struct {
				edge        planning.OwnershipEdge
				sourceDocID string
			}{
				{
					edge: planning.OwnershipEdge{
						AssetRef:       "property:home",
						CurrentTitling: planning.OwnershipTitle{Kind: planning.OwnershipTitleJoint, HolderRefs: []planning.AssetRef{"entity:alex", "entity:ren"}},
						TargetTitling:  planning.OwnershipTitle{Kind: planning.OwnershipTitleTrust, HolderRefs: []planning.AssetRef{"entity:elm"}},
						FundingStatus:  planning.OwnershipFundingPending,
						Owners: []planning.OwnershipShare{
							{EntityRef: "entity:alex", Bps: 5000},
							{EntityRef: "entity:ren", Bps: 5000},
						},
						Beneficiaries: planning.BeneficiaryDesignations{
							Applicability: planning.BeneficiaryApplicabilityNotApplicable,
							Primary:       []planning.OwnershipShare{}, // verifies empty slice normalizes to nil
							Contingent:    []planning.OwnershipShare{},
						},
						TransferEvidence: planning.TransferEvidenceSurvivorship,
						VerifiedAsOf:     "2026-06-01",
					},
					sourceDocID: "doc:deed-2020-05",
				},
				{
					edge: planning.OwnershipEdge{
						AssetRef:       "policy:life-term-1",
						CurrentTitling: planning.OwnershipTitle{Kind: planning.OwnershipTitleIndividual, HolderRefs: []planning.AssetRef{"entity:alex"}},
						TargetTitling:  planning.OwnershipTitle{Kind: planning.OwnershipTitleIndividual, HolderRefs: []planning.AssetRef{"entity:alex"}},
						FundingStatus:  planning.OwnershipFundingIntentionallyOutside,
						Owners:         []planning.OwnershipShare{{EntityRef: "entity:alex", Bps: 10000}},
						Beneficiaries: planning.BeneficiaryDesignations{
							Applicability: planning.BeneficiaryApplicabilityDesignated,
							Primary: []planning.OwnershipShare{
								{EntityRef: "entity:ren", Bps: 5000},
								{EntityRef: "entity:elm", Bps: 5000},
							},
							Contingent: []planning.OwnershipShare{
								{EntityRef: "entity:oak-llc", Bps: 5000},
								{EntityRef: "entity:est-1", Bps: 5000},
							},
						},
						VerifiedAsOf: "2026-06-01",
					},
					sourceDocID: "doc:policy%3A123%20schedule",
				},
				{
					edge: planning.OwnershipEdge{
						AssetRef:       "account:A%3AB%201",
						CurrentTitling: planning.OwnershipTitle{Kind: planning.OwnershipTitleIndividual, HolderRefs: []planning.AssetRef{"entity:A%3AB%201"}},
						TargetTitling:  planning.OwnershipTitle{Kind: planning.OwnershipTitleIndividual, HolderRefs: []planning.AssetRef{"entity:A%3AB%201"}},
						FundingStatus:  planning.OwnershipFundingIntentionallyOutside,
						Owners:         []planning.OwnershipShare{{EntityRef: "entity:A%3AB%201", Bps: 10000}},
					},
					sourceDocID: "doc:https%3A%2F%2Fexample.invalid%2Fstmt.pdf",
				},
				{
					edge: planning.OwnershipEdge{
						AssetRef:       "account:ira-alex",
						CurrentTitling: planning.OwnershipTitle{Kind: planning.OwnershipTitleIndividual, HolderRefs: []planning.AssetRef{"entity:alex"}},
						TargetTitling:  planning.OwnershipTitle{Kind: planning.OwnershipTitleIndividual, HolderRefs: []planning.AssetRef{"entity:alex"}},
						FundingStatus:  planning.OwnershipFundingIntentionallyOutside,
						Owners:         []planning.OwnershipShare{{EntityRef: "entity:alex", Bps: 10000}},
						Beneficiaries: planning.BeneficiaryDesignations{
							Applicability: planning.BeneficiaryApplicabilityDesignated,
							Primary:       []planning.OwnershipShare{{EntityRef: "entity:ren", Bps: 10000}},
							Contingent: []planning.OwnershipShare{
								{EntityRef: "entity:kit", Bps: 5000},
								{EntityRef: "entity:jo", Bps: 5000},
							},
						},
						VerifiedAsOf: "2026-06-01",
					},
					sourceDocID: "doc:ira-ben-2026",
				},
				{
					edge: planning.OwnershipEdge{
						AssetRef:       "account:joint-broker",
						CurrentTitling: planning.OwnershipTitle{Kind: planning.OwnershipTitleTrust, HolderRefs: []planning.AssetRef{"entity:elm"}},
						TargetTitling:  planning.OwnershipTitle{Kind: planning.OwnershipTitleTrust, HolderRefs: []planning.AssetRef{"entity:elm"}},
						FundingStatus:  planning.OwnershipFundingFunded,
						Owners:         []planning.OwnershipShare{{EntityRef: "entity:elm", Bps: 10000}},
						Beneficiaries:  planning.BeneficiaryDesignations{Applicability: planning.BeneficiaryApplicabilityNotApplicable},
						VerifiedAsOf:   "2026-06-01",
					},
					sourceDocID: "doc:broker-retitle",
				},
				{
					edge: planning.OwnershipEdge{
						AssetRef:       "grant:rsu-2026",
						CurrentTitling: planning.OwnershipTitle{Kind: planning.OwnershipTitleIndividual, HolderRefs: []planning.AssetRef{"entity:alex"}},
						TargetTitling:  planning.OwnershipTitle{Kind: planning.OwnershipTitleIndividual, HolderRefs: []planning.AssetRef{"entity:alex"}},
						FundingStatus:  planning.OwnershipFundingIntentionallyOutside,
						Owners:         []planning.OwnershipShare{{EntityRef: "entity:alex", Bps: 10000}},
						Beneficiaries:  planning.BeneficiaryDesignations{Applicability: planning.BeneficiaryApplicabilityNotApplicable},
						VerifiedAsOf:   "2026-06-01",
					},
					sourceDocID: "doc:grant-2026",
				},
				{
					edge: planning.OwnershipEdge{
						AssetRef:       "other:https%3A%2F%2Fexample.invalid%2Fugma%20acct",
						CurrentTitling: planning.OwnershipTitle{Kind: planning.OwnershipTitleUGMA, HolderRefs: []planning.AssetRef{"entity:kit"}, CustodianRef: "entity:alex"},
						TargetTitling:  planning.OwnershipTitle{Kind: planning.OwnershipTitleUGMA, HolderRefs: []planning.AssetRef{"entity:kit"}, CustodianRef: "entity:alex"},
						FundingStatus:  planning.OwnershipFundingIntentionallyOutside,
						Owners:         []planning.OwnershipShare{{EntityRef: "entity:kit", Bps: 10000}},
						Beneficiaries:  planning.BeneficiaryDesignations{Applicability: planning.BeneficiaryApplicabilityNotApplicable},
					},
					sourceDocID: "doc:ugma-open",
				},
				{
					edge: planning.OwnershipEdge{
						AssetRef:       "other:llc-holding",
						CurrentTitling: planning.OwnershipTitle{Kind: planning.OwnershipTitleLLC, HolderRefs: []planning.AssetRef{"entity:oak-llc"}},
						TargetTitling:  planning.OwnershipTitle{Kind: planning.OwnershipTitleLLC, HolderRefs: []planning.AssetRef{"entity:oak-llc"}},
						FundingStatus:  planning.OwnershipFundingIntentionallyOutside,
						Owners:         []planning.OwnershipShare{{EntityRef: "entity:oak-llc", Bps: 10000}},
					},
				},
				{
					edge: planning.OwnershipEdge{
						AssetRef:       "other:estate-item",
						CurrentTitling: planning.OwnershipTitle{Kind: planning.OwnershipTitleEstate, HolderRefs: []planning.AssetRef{"entity:est-1"}},
						TargetTitling:  planning.OwnershipTitle{Kind: planning.OwnershipTitleEstate, HolderRefs: []planning.AssetRef{"entity:est-1"}},
						FundingStatus:  planning.OwnershipFundingIntentionallyOutside,
						Owners:         []planning.OwnershipShare{{EntityRef: "entity:est-1", Bps: 10000}},
					},
				},
			}

			for _, item := range edges {
				saved, err := h.SaveOwnershipEdge(ctx, planning.SaveOwnershipEdgeRequest{
					Payload:       item.edge,
					EffectiveAt:   "2026-06-01",
					ActorEntityID: "entity:alex",
					SourceDocID:   item.sourceDocID,
					ProposalID:    "prop-edge-1",
				})
				if err != nil {
					t.Fatalf("SaveOwnershipEdge(%s): %v", item.edge.AssetRef, err)
				}
				wantPayload := item.edge
				if len(wantPayload.Beneficiaries.Primary) == 0 {
					wantPayload.Beneficiaries.Primary = nil
				}
				if len(wantPayload.Beneficiaries.Contingent) == 0 {
					wantPayload.Beneficiaries.Contingent = nil
				}
				if saved.SchemaVersion != 1 || saved.Revision != "1" || saved.Status != planning.EnvelopeStatusActive ||
					saved.EffectiveAt != "2026-06-01" || saved.ActorEntityID != "entity:alex" ||
					saved.SourceDocID != item.sourceDocID || saved.ProposalID != "prop-edge-1" ||
					!reflect.DeepEqual(saved.Payload, wantPayload) {
					t.Fatalf("unexpected saved edge %s: %+v", item.edge.AssetRef, saved)
				}
				if _, err := storage.ValidateRecordedAt(saved.RecordedAt); err != nil {
					t.Fatalf("invalid recordedAt %q: %v", saved.RecordedAt, err)
				}
				got, err := h.GetOwnershipEdge(ctx, item.edge.AssetRef)
				if err != nil || !reflect.DeepEqual(got, saved) {
					t.Fatalf("GetOwnershipEdge(%s) = (%+v, %v), want %+v", item.edge.AssetRef, got, err, saved)
				}
			}

			// List returns active edges in ascending canonical AssetRef order.
			list, err := h.ListOwnershipEdges(ctx)
			if err != nil {
				t.Fatalf("ListOwnershipEdges: %v", err)
			}
			wantOrder := []planning.AssetRef{
				"account:A%3AB%201",
				"account:ira-alex",
				"account:joint-broker",
				"grant:rsu-2026",
				"other:estate-item",
				"other:https%3A%2F%2Fexample.invalid%2Fugma%20acct",
				"other:llc-holding",
				"policy:life-term-1",
				"property:home",
			}
			if len(list) != len(wantOrder) {
				t.Fatalf("list len = %d, want %d", len(list), len(wantOrder))
			}
			for i, wantRef := range wantOrder {
				if list[i].Payload.AssetRef != wantRef {
					t.Fatalf("list[%d].AssetRef = %q, want %q", i, list[i].Payload.AssetRef, wantRef)
				}
			}

			// Replace property:home at rev "1" -> rev "2" (deed retitled into Elm Trust); rev "1" stays immutable.
			fundedHome := planning.OwnershipEdge{
				AssetRef:       "property:home",
				CurrentTitling: planning.OwnershipTitle{Kind: planning.OwnershipTitleTrust, HolderRefs: []planning.AssetRef{"entity:elm"}},
				TargetTitling:  planning.OwnershipTitle{Kind: planning.OwnershipTitleTrust, HolderRefs: []planning.AssetRef{"entity:elm"}},
				FundingStatus:  planning.OwnershipFundingFunded,
				Owners:         []planning.OwnershipShare{{EntityRef: "entity:elm", Bps: 10000}},
				Beneficiaries:  planning.BeneficiaryDesignations{Applicability: planning.BeneficiaryApplicabilityNotApplicable},
				VerifiedAsOf:   "2026-06-15",
			}
			rev2, err := h.SaveOwnershipEdge(ctx, planning.SaveOwnershipEdgeRequest{
				Payload:          fundedHome,
				EffectiveAt:      "2026-06-15",
				ExpectedRevision: "1",
				ActorEntityID:    "entity:ren",
				SourceDocID:      "doc:recorded-deed-2026-06-15",
			})
			if err != nil || rev2.Revision != "2" || rev2.Status != planning.EnvelopeStatusActive || !reflect.DeepEqual(rev2.Payload, fundedHome) {
				t.Fatalf("replace property:home = (%+v, %v)", rev2, err)
			}

			// Verify immutable C0 revision history and bi-temporal ReadAsOf.
			revs := readOwnershipRevisions[planning.OwnershipEdge](t, ctx, st, "v1/ownershipedgerev", "property:home")
			if len(revs) != 2 || revs[0].Revision != "1" || revs[0].Payload.FundingStatus != planning.OwnershipFundingPending ||
				revs[1].Revision != "2" || revs[1].Payload.FundingStatus != planning.OwnershipFundingFunded {
				t.Fatalf("unexpected property:home revision history: %+v", revs)
			}
			if err := st.View(ctx, func(r household.Reader) error {
				asOfJune1, err := planning.ReadAsOf[planning.OwnershipEdge](r, "v1/ownershipedgerev", []string{"property:home"}, planning.AsOfQuery{EffectiveDate: "2026-06-01"}, 1, nil)
				if err != nil || asOfJune1.Revision != "1" || asOfJune1.Payload.FundingStatus != planning.OwnershipFundingPending {
					t.Fatalf("ReadAsOf 2026-06-01 = (%+v, %v)", asOfJune1, err)
				}
				asOfJune15, err := planning.ReadAsOf[planning.OwnershipEdge](r, "v1/ownershipedgerev", []string{"property:home"}, planning.AsOfQuery{EffectiveDate: "2026-06-15"}, 1, nil)
				if err != nil || asOfJune15.Revision != "2" || asOfJune15.Payload.FundingStatus != planning.OwnershipFundingFunded {
					t.Fatalf("ReadAsOf 2026-06-15 = (%+v, %v)", asOfJune15, err)
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}

			// Capture state before error cases to assert failed-write immutability.
			stateBefore := mustHouseholdState(t, ctx, h)

			// Duplicate create -> ErrAlreadyExists.
			if _, err := h.SaveOwnershipEdge(ctx, planning.SaveOwnershipEdgeRequest{
				Payload:     fundedHome,
				EffectiveAt: "2026-06-20",
			}); !errors.Is(err, planning.ErrAlreadyExists) || !errors.Is(err, planning.ErrScenarioExists) {
				t.Fatalf("duplicate create err = %v, want ErrAlreadyExists", err)
			}

			// Stale revision replace -> ErrRevisionConflict only.
			for _, stale := range []planning.Revision{"1", "99", "stale-token"} {
				if _, err := h.SaveOwnershipEdge(ctx, planning.SaveOwnershipEdgeRequest{
					Payload:          fundedHome,
					EffectiveAt:      "2026-06-20",
					ExpectedRevision: stale,
				}); !errors.Is(err, planning.ErrRevisionConflict) || errors.Is(err, planning.ErrInvalidInput) {
					t.Fatalf("stale replace (%q) err = %v, want ErrRevisionConflict only", stale, err)
				}
			}

			// Missing edge replace / get / archive -> ErrNotFound.
			if _, err := h.SaveOwnershipEdge(ctx, planning.SaveOwnershipEdgeRequest{
				Payload: planning.OwnershipEdge{
					AssetRef:       "policy:ghost",
					CurrentTitling: planning.OwnershipTitle{Kind: planning.OwnershipTitleIndividual, HolderRefs: []planning.AssetRef{"entity:alex"}},
					TargetTitling:  planning.OwnershipTitle{Kind: planning.OwnershipTitleIndividual, HolderRefs: []planning.AssetRef{"entity:alex"}},
					FundingStatus:  planning.OwnershipFundingIntentionallyOutside,
					Owners:         []planning.OwnershipShare{{EntityRef: "entity:alex", Bps: 10000}},
				},
				EffectiveAt:      "2026-06-20",
				ExpectedRevision: "1",
			}); !errors.Is(err, planning.ErrNotFound) || !errors.Is(err, household.ErrNotFound) {
				t.Fatalf("replace missing edge err = %v, want ErrNotFound", err)
			}
			if _, err := h.GetOwnershipEdge(ctx, "policy:ghost"); !errors.Is(err, planning.ErrNotFound) {
				t.Fatalf("GetOwnershipEdge(missing) err = %v, want ErrNotFound", err)
			}
			if _, err := h.ArchiveOwnershipEdge(ctx, planning.ArchiveOwnershipEdgeRequest{
				AssetRef:         "policy:ghost",
				EffectiveAt:      "2026-06-20",
				ExpectedRevision: "1",
			}); !errors.Is(err, planning.ErrNotFound) {
				t.Fatalf("ArchiveOwnershipEdge(missing) err = %v, want ErrNotFound", err)
			}
			if _, err := h.ArchiveOwnershipEdge(ctx, planning.ArchiveOwnershipEdgeRequest{
				AssetRef:         "property:home",
				EffectiveAt:      "2026-06-20",
				ExpectedRevision: "1",
			}); !errors.Is(err, planning.ErrRevisionConflict) {
				t.Fatalf("ArchiveOwnershipEdge(stale) err = %v, want ErrRevisionConflict", err)
			}

			if got := mustHouseholdState(t, ctx, h); got.Digest != stateBefore.Digest || got.OwnershipEdges != stateBefore.OwnershipEdges {
				t.Fatalf("failed edge writes mutated HouseholdState:\nbefore=%+v\nafter=%+v", stateBefore, got)
			}

			// Archive policy:life-term-1 -> rev "2" tombstoned, hidden from Get/List, assetRef reserved.
			archived, err := h.ArchiveOwnershipEdge(ctx, planning.ArchiveOwnershipEdgeRequest{
				AssetRef:         "policy:life-term-1",
				EffectiveAt:      "2026-07-01",
				ExpectedRevision: "1",
				ActorEntityID:    "entity:alex",
				SourceDocID:      "doc:policy-lapsed",
				ProposalID:       "prop-archive-policy",
			})
			if err != nil || archived.Revision != "2" || archived.Status != planning.EnvelopeStatusTombstoned ||
				archived.Payload.AssetRef != "policy:life-term-1" || archived.SourceDocID != "doc:policy-lapsed" {
				t.Fatalf("ArchiveOwnershipEdge = (%+v, %v)", archived, err)
			}
			if _, err := h.GetOwnershipEdge(ctx, "policy:life-term-1"); !errors.Is(err, planning.ErrNotFound) {
				t.Fatalf("Get archived edge err = %v, want ErrNotFound", err)
			}
			afterList, err := h.ListOwnershipEdges(ctx)
			if err != nil || len(afterList) != len(wantOrder)-1 {
				t.Fatalf("ListOwnershipEdges after archive = (%d, %v), want %d", len(afterList), err, len(wantOrder)-1)
			}

			// Re-creating archived assetRef fails with ErrAlreadyExists (key stays reserved).
			stateAfterArchive := mustHouseholdState(t, ctx, h)
			if _, err := h.SaveOwnershipEdge(ctx, planning.SaveOwnershipEdgeRequest{
				Payload: planning.OwnershipEdge{
					AssetRef:       "policy:life-term-1",
					CurrentTitling: planning.OwnershipTitle{Kind: planning.OwnershipTitleIndividual, HolderRefs: []planning.AssetRef{"entity:alex"}},
					TargetTitling:  planning.OwnershipTitle{Kind: planning.OwnershipTitleIndividual, HolderRefs: []planning.AssetRef{"entity:alex"}},
					FundingStatus:  planning.OwnershipFundingIntentionallyOutside,
					Owners:         []planning.OwnershipShare{{EntityRef: "entity:alex", Bps: 10000}},
				},
				EffectiveAt: "2026-07-02",
			}); !errors.Is(err, planning.ErrAlreadyExists) {
				t.Fatalf("recreate archived assetRef err = %v, want ErrAlreadyExists", err)
			}
			// Replacing archived assetRef with revision fails with ErrNotFound.
			if _, err := h.SaveOwnershipEdge(ctx, planning.SaveOwnershipEdgeRequest{
				Payload: planning.OwnershipEdge{
					AssetRef:       "policy:life-term-1",
					CurrentTitling: planning.OwnershipTitle{Kind: planning.OwnershipTitleIndividual, HolderRefs: []planning.AssetRef{"entity:alex"}},
					TargetTitling:  planning.OwnershipTitle{Kind: planning.OwnershipTitleIndividual, HolderRefs: []planning.AssetRef{"entity:alex"}},
					FundingStatus:  planning.OwnershipFundingIntentionallyOutside,
					Owners:         []planning.OwnershipShare{{EntityRef: "entity:alex", Bps: 10000}},
				},
				EffectiveAt:      "2026-07-02",
				ExpectedRevision: "2",
			}); !errors.Is(err, planning.ErrNotFound) {
				t.Fatalf("replace archived assetRef err = %v, want ErrNotFound", err)
			}
			if got := mustHouseholdState(t, ctx, h); got.Digest != stateAfterArchive.Digest {
				t.Fatalf("failed writes on archived edge mutated HouseholdState")
			}

			// Archiving a native account AFTER creating an edge leaves the edge readable
			// (for audit orphaned detection), blocks replacing it, and still allows archiving the edge.
			acctDetail, err := h.InvestmentAccount(ctx, "A:B 1")
			if err != nil {
				t.Fatalf("InvestmentAccount(A:B 1): %v", err)
			}
			if _, err := h.ArchiveInvestmentAccount(ctx, "A:B 1", acctDetail.Revision); err != nil {
				t.Fatalf("ArchiveInvestmentAccount(A:B 1): %v", err)
			}
			orphaned, err := h.GetOwnershipEdge(ctx, "account:A%3AB%201")
			if err != nil || orphaned.Revision != "1" {
				t.Fatalf("GetOwnershipEdge(orphaned) = (%+v, %v)", orphaned, err)
			}
			_, err = h.SaveOwnershipEdge(ctx, planning.SaveOwnershipEdgeRequest{
				Payload:          orphaned.Payload,
				EffectiveAt:      "2026-07-10",
				ExpectedRevision: "1",
			})
			assertOwnershipInvalidPointer(t, err, "/payload/assetRef")
			if !strings.Contains(err.Error(), "is archived") {
				t.Fatalf("expected archived message, got: %v", err)
			}
			if _, err := h.ArchiveOwnershipEdge(ctx, planning.ArchiveOwnershipEdgeRequest{
				AssetRef:         "account:A%3AB%201",
				EffectiveAt:      "2026-07-11",
				ExpectedRevision: "1",
			}); err != nil {
				t.Fatalf("ArchiveOwnershipEdge(orphaned): %v", err)
			}

			assertStoreClean(t, ctx, st)
		})
	}
}

func TestOwnershipEdgeReferenceAndEntityKindValidation(t *testing.T) {
	ctx := t.Context()
	for _, backend := range ownershipTestBackends() {
		t.Run(backend.name, func(t *testing.T) {
			h, st := backend.open(t)
			seedFamilyEntities(t, ctx, h)
			seedOwnershipNativeAssets(t, ctx, h)

			// Archive one person entity so archived vs active entity checks are exercised.
			if _, err := h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
				Payload:     planning.HouseholdEntity{ID: "archived-person", Kind: planning.HouseholdEntityPerson, DisplayName: "Former Member"},
				EffectiveAt: "2026-06-01",
			}); err != nil {
				t.Fatal(err)
			}
			if _, err := h.ArchiveHouseholdEntity(ctx, planning.ArchiveHouseholdEntityRequest{
				ID:               "archived-person",
				EffectiveAt:      "2026-06-02",
				ExpectedRevision: "1",
			}); err != nil {
				t.Fatal(err)
			}

			// Verify native account legacy owner label ("Legacy Alex Label") is NEVER inferred as an entity.
			stateBefore := mustHouseholdState(t, ctx, h)
			_, err := h.SaveOwnershipEdge(ctx, planning.SaveOwnershipEdgeRequest{
				Payload: planning.OwnershipEdge{
					AssetRef:       "account:ira-alex",
					CurrentTitling: planning.OwnershipTitle{Kind: planning.OwnershipTitleIndividual, HolderRefs: []planning.AssetRef{"entity:Legacy%20Alex%20Label"}},
					TargetTitling:  planning.OwnershipTitle{Kind: planning.OwnershipTitleIndividual, HolderRefs: []planning.AssetRef{"entity:Legacy%20Alex%20Label"}},
					FundingStatus:  planning.OwnershipFundingIntentionallyOutside,
					Owners:         []planning.OwnershipShare{{EntityRef: "entity:Legacy%20Alex%20Label", Bps: 10000}},
				},
				EffectiveAt: "2026-06-01",
			})
			assertOwnershipInvalidPointer(t, err, "/payload/currentTitling/holderRefs/0")

			baseEdge := func() planning.OwnershipEdge {
				return planning.OwnershipEdge{
					AssetRef:       "policy:base",
					CurrentTitling: planning.OwnershipTitle{Kind: planning.OwnershipTitleIndividual, HolderRefs: []planning.AssetRef{"entity:alex"}},
					TargetTitling:  planning.OwnershipTitle{Kind: planning.OwnershipTitleIndividual, HolderRefs: []planning.AssetRef{"entity:alex"}},
					FundingStatus:  planning.OwnershipFundingIntentionallyOutside,
					Owners:         []planning.OwnershipShare{{EntityRef: "entity:alex", Bps: 10000}},
				}
			}

			cases := []struct {
				name        string
				req         planning.SaveOwnershipEdgeRequest
				wantPointer string
				wantSubstr  string
			}{
				{
					name: "missing_native_account",
					req: planning.SaveOwnershipEdgeRequest{
						Payload: func() planning.OwnershipEdge {
							e := baseEdge()
							e.AssetRef = "account:no-such-acct"
							return e
						}(),
						EffectiveAt: "2026-06-01",
					},
					wantPointer: "/payload/assetRef",
					wantSubstr:  "does not exist",
				},
				{
					name: "archived_native_account",
					req: planning.SaveOwnershipEdgeRequest{
						Payload: func() planning.OwnershipEdge {
							e := baseEdge()
							e.AssetRef = "account:old-acct"
							return e
						}(),
						EffectiveAt: "2026-06-01",
					},
					wantPointer: "/payload/assetRef",
					wantSubstr:  "is archived",
				},
				{
					name: "missing_native_property",
					req: planning.SaveOwnershipEdgeRequest{
						Payload: func() planning.OwnershipEdge {
							e := baseEdge()
							e.AssetRef = "property:no-such-home"
							return e
						}(),
						EffectiveAt: "2026-06-01",
					},
					wantPointer: "/payload/assetRef",
					wantSubstr:  "does not exist",
				},
				{
					name: "archived_native_property",
					req: planning.SaveOwnershipEdgeRequest{
						Payload: func() planning.OwnershipEdge {
							e := baseEdge()
							e.AssetRef = "property:old-home"
							return e
						}(),
						EffectiveAt: "2026-06-01",
					},
					wantPointer: "/payload/assetRef",
					wantSubstr:  "is archived",
				},
				{
					name: "missing_native_grant",
					req: planning.SaveOwnershipEdgeRequest{
						Payload: func() planning.OwnershipEdge {
							e := baseEdge()
							e.AssetRef = "grant:no-such-grant"
							return e
						}(),
						EffectiveAt: "2026-06-01",
					},
					wantPointer: "/payload/assetRef",
					wantSubstr:  "does not exist",
				},
				{
					name: "archived_native_grant",
					req: planning.SaveOwnershipEdgeRequest{
						Payload: func() planning.OwnershipEdge {
							e := baseEdge()
							e.AssetRef = "grant:old-grant"
							return e
						}(),
						EffectiveAt: "2026-06-01",
					},
					wantPointer: "/payload/assetRef",
					wantSubstr:  "is archived",
				},
				{
					name: "doc_ref_as_asset_ref_rejected",
					req: planning.SaveOwnershipEdgeRequest{
						Payload: func() planning.OwnershipEdge {
							e := baseEdge()
							e.AssetRef = "doc:deed-1"
							return e
						}(),
						EffectiveAt: "2026-06-01",
					},
					wantPointer: "/payload/assetRef",
				},
				{
					name: "entity_ref_as_asset_ref_rejected",
					req: planning.SaveOwnershipEdgeRequest{
						Payload: func() planning.OwnershipEdge {
							e := baseEdge()
							e.AssetRef = "entity:alex"
							return e
						}(),
						EffectiveAt: "2026-06-01",
					},
					wantPointer: "/payload/assetRef",
				},
				{
					name: "person_as_current_trust_holder",
					req: planning.SaveOwnershipEdgeRequest{
						Payload: planning.OwnershipEdge{
							AssetRef:       "policy:bad-trust-cur",
							CurrentTitling: planning.OwnershipTitle{Kind: planning.OwnershipTitleTrust, HolderRefs: []planning.AssetRef{"entity:alex"}},
							TargetTitling:  planning.OwnershipTitle{Kind: planning.OwnershipTitleTrust, HolderRefs: []planning.AssetRef{"entity:alex"}},
							FundingStatus:  planning.OwnershipFundingFunded,
							Owners:         []planning.OwnershipShare{{EntityRef: "entity:alex", Bps: 10000}},
						},
						EffectiveAt: "2026-06-01",
					},
					wantPointer: "/payload/currentTitling/holderRefs/0",
					wantSubstr:  "requires trust holder",
				},
				{
					name: "person_as_target_trust_holder",
					req: planning.SaveOwnershipEdgeRequest{
						Payload: planning.OwnershipEdge{
							AssetRef:       "policy:bad-trust-tgt",
							CurrentTitling: planning.OwnershipTitle{Kind: planning.OwnershipTitleIndividual, HolderRefs: []planning.AssetRef{"entity:alex"}},
							TargetTitling:  planning.OwnershipTitle{Kind: planning.OwnershipTitleTrust, HolderRefs: []planning.AssetRef{"entity:ren"}},
							FundingStatus:  planning.OwnershipFundingPending,
							Owners:         []planning.OwnershipShare{{EntityRef: "entity:alex", Bps: 10000}},
						},
						EffectiveAt: "2026-06-01",
					},
					wantPointer: "/payload/targetTitling/holderRefs/0",
					wantSubstr:  "requires trust holder",
				},
				{
					name: "trust_as_individual_holder",
					req: planning.SaveOwnershipEdgeRequest{
						Payload: planning.OwnershipEdge{
							AssetRef:       "policy:bad-ind",
							CurrentTitling: planning.OwnershipTitle{Kind: planning.OwnershipTitleIndividual, HolderRefs: []planning.AssetRef{"entity:elm"}},
							TargetTitling:  planning.OwnershipTitle{Kind: planning.OwnershipTitleIndividual, HolderRefs: []planning.AssetRef{"entity:elm"}},
							FundingStatus:  planning.OwnershipFundingIntentionallyOutside,
							Owners:         []planning.OwnershipShare{{EntityRef: "entity:elm", Bps: 10000}},
						},
						EffectiveAt: "2026-06-01",
					},
					wantPointer: "/payload/currentTitling/holderRefs/0",
					wantSubstr:  "requires person holder",
				},
				{
					name: "llc_as_joint_co_holder",
					req: planning.SaveOwnershipEdgeRequest{
						Payload: planning.OwnershipEdge{
							AssetRef:       "policy:bad-joint",
							CurrentTitling: planning.OwnershipTitle{Kind: planning.OwnershipTitleJoint, HolderRefs: []planning.AssetRef{"entity:alex", "entity:oak-llc"}},
							TargetTitling:  planning.OwnershipTitle{Kind: planning.OwnershipTitleJoint, HolderRefs: []planning.AssetRef{"entity:alex", "entity:oak-llc"}},
							FundingStatus:  planning.OwnershipFundingIntentionallyOutside,
							Owners: []planning.OwnershipShare{
								{EntityRef: "entity:alex", Bps: 5000},
								{EntityRef: "entity:oak-llc", Bps: 5000},
							},
						},
						EffectiveAt: "2026-06-01",
					},
					wantPointer: "/payload/currentTitling/holderRefs/1",
					wantSubstr:  "requires person holder",
				},
				{
					name: "person_as_llc_holder",
					req: planning.SaveOwnershipEdgeRequest{
						Payload: planning.OwnershipEdge{
							AssetRef:       "policy:bad-llc",
							CurrentTitling: planning.OwnershipTitle{Kind: planning.OwnershipTitleLLC, HolderRefs: []planning.AssetRef{"entity:alex"}},
							TargetTitling:  planning.OwnershipTitle{Kind: planning.OwnershipTitleLLC, HolderRefs: []planning.AssetRef{"entity:alex"}},
							FundingStatus:  planning.OwnershipFundingIntentionallyOutside,
							Owners:         []planning.OwnershipShare{{EntityRef: "entity:alex", Bps: 10000}},
						},
						EffectiveAt: "2026-06-01",
					},
					wantPointer: "/payload/currentTitling/holderRefs/0",
					wantSubstr:  "requires llc holder",
				},
				{
					name: "person_as_estate_holder",
					req: planning.SaveOwnershipEdgeRequest{
						Payload: planning.OwnershipEdge{
							AssetRef:       "policy:bad-estate",
							CurrentTitling: planning.OwnershipTitle{Kind: planning.OwnershipTitleEstate, HolderRefs: []planning.AssetRef{"entity:alex"}},
							TargetTitling:  planning.OwnershipTitle{Kind: planning.OwnershipTitleEstate, HolderRefs: []planning.AssetRef{"entity:alex"}},
							FundingStatus:  planning.OwnershipFundingIntentionallyOutside,
							Owners:         []planning.OwnershipShare{{EntityRef: "entity:alex", Bps: 10000}},
						},
						EffectiveAt: "2026-06-01",
					},
					wantPointer: "/payload/currentTitling/holderRefs/0",
					wantSubstr:  "requires estate holder",
				},
				{
					name: "trust_as_ugma_custodian",
					req: planning.SaveOwnershipEdgeRequest{
						Payload: planning.OwnershipEdge{
							AssetRef:       "policy:bad-custodian",
							CurrentTitling: planning.OwnershipTitle{Kind: planning.OwnershipTitleUGMA, HolderRefs: []planning.AssetRef{"entity:kit"}, CustodianRef: "entity:elm"},
							TargetTitling:  planning.OwnershipTitle{Kind: planning.OwnershipTitleUGMA, HolderRefs: []planning.AssetRef{"entity:kit"}, CustodianRef: "entity:elm"},
							FundingStatus:  planning.OwnershipFundingIntentionallyOutside,
							Owners:         []planning.OwnershipShare{{EntityRef: "entity:kit", Bps: 10000}},
						},
						EffectiveAt: "2026-06-01",
					},
					wantPointer: "/payload/currentTitling/custodianRef",
					wantSubstr:  "requires a person entity",
				},
				{
					name: "archived_entity_as_custodian",
					req: planning.SaveOwnershipEdgeRequest{
						Payload: planning.OwnershipEdge{
							AssetRef:       "policy:archived-custodian",
							CurrentTitling: planning.OwnershipTitle{Kind: planning.OwnershipTitleUTMA, HolderRefs: []planning.AssetRef{"entity:kit"}, CustodianRef: "entity:archived-person"},
							TargetTitling:  planning.OwnershipTitle{Kind: planning.OwnershipTitleUTMA, HolderRefs: []planning.AssetRef{"entity:kit"}, CustodianRef: "entity:archived-person"},
							FundingStatus:  planning.OwnershipFundingIntentionallyOutside,
							Owners:         []planning.OwnershipShare{{EntityRef: "entity:kit", Bps: 10000}},
						},
						EffectiveAt: "2026-06-01",
					},
					wantPointer: "/payload/currentTitling/custodianRef",
					wantSubstr:  "does not exist or is archived",
				},
				{
					name: "missing_target_trust_entity",
					req: planning.SaveOwnershipEdgeRequest{
						Payload: planning.OwnershipEdge{
							AssetRef:       "policy:missing-target",
							CurrentTitling: planning.OwnershipTitle{Kind: planning.OwnershipTitleIndividual, HolderRefs: []planning.AssetRef{"entity:alex"}},
							TargetTitling:  planning.OwnershipTitle{Kind: planning.OwnershipTitleTrust, HolderRefs: []planning.AssetRef{"entity:ghost-trust"}},
							FundingStatus:  planning.OwnershipFundingPending,
							Owners:         []planning.OwnershipShare{{EntityRef: "entity:alex", Bps: 10000}},
						},
						EffectiveAt: "2026-06-01",
					},
					wantPointer: "/payload/targetTitling/holderRefs/0",
					wantSubstr:  "does not exist or is archived",
				},
				{
					name: "archived_primary_beneficiary",
					req: planning.SaveOwnershipEdgeRequest{
						Payload: func() planning.OwnershipEdge {
							e := baseEdge()
							e.Beneficiaries = planning.BeneficiaryDesignations{
								Applicability: planning.BeneficiaryApplicabilityDesignated,
								Primary:       []planning.OwnershipShare{{EntityRef: "entity:archived-person", Bps: 10000}},
							}
							return e
						}(),
						EffectiveAt: "2026-06-01",
					},
					wantPointer: "/payload/beneficiaries/primary/0/entityRef",
					wantSubstr:  "does not exist or is archived",
				},
				{
					name: "missing_contingent_beneficiary",
					req: planning.SaveOwnershipEdgeRequest{
						Payload: func() planning.OwnershipEdge {
							e := baseEdge()
							e.Beneficiaries = planning.BeneficiaryDesignations{
								Applicability: planning.BeneficiaryApplicabilityDesignated,
								Primary:       []planning.OwnershipShare{{EntityRef: "entity:ren", Bps: 10000}},
								Contingent:    []planning.OwnershipShare{{EntityRef: "entity:ghost-ben", Bps: 10000}},
							}
							return e
						}(),
						EffectiveAt: "2026-06-01",
					},
					wantPointer: "/payload/beneficiaries/contingent/0/entityRef",
					wantSubstr:  "does not exist or is archived",
				},
				{
					name: "invalid_effective_at",
					req: planning.SaveOwnershipEdgeRequest{
						Payload:     baseEdge(),
						EffectiveAt: "2026-02-30",
					},
					wantPointer: "/effectiveAt",
				},
				{
					name: "control_char_source_doc",
					req: planning.SaveOwnershipEdgeRequest{
						Payload:     baseEdge(),
						EffectiveAt: "2026-06-01",
						SourceDocID: "doc:bad\ndoc",
					},
					wantPointer: "/sourceDocId",
				},
			}

			for _, tc := range cases {
				t.Run(tc.name, func(t *testing.T) {
					_, err := h.SaveOwnershipEdge(ctx, tc.req)
					assertOwnershipInvalidPointer(t, err, tc.wantPointer)
					if tc.wantSubstr != "" && !strings.Contains(err.Error(), tc.wantSubstr) {
						t.Fatalf("err = %q, want substring %q", err.Error(), tc.wantSubstr)
					}
				})
			}

			// Invalid assetRef keys on GetOwnershipEdge and ArchiveOwnershipEdge.
			for _, badRef := range []planning.AssetRef{"", "entity:alex", "doc:deed-1", "account:A:B", "account:A%3ab"} {
				if _, err := h.GetOwnershipEdge(ctx, badRef); err == nil {
					t.Fatalf("GetOwnershipEdge(%q) unexpectedly succeeded", badRef)
				} else {
					assertOwnershipInvalidPointer(t, err, "/assetRef")
				}
				if _, err := h.ArchiveOwnershipEdge(ctx, planning.ArchiveOwnershipEdgeRequest{
					AssetRef:         badRef,
					EffectiveAt:      "2026-06-01",
					ExpectedRevision: "1",
				}); err == nil {
					t.Fatalf("ArchiveOwnershipEdge(%q) unexpectedly succeeded", badRef)
				} else {
					assertOwnershipInvalidPointer(t, err, "/assetRef")
				}
			}

			// Strict JSON unmarshaling rejects unknown fields on request types.
			var saveReq planning.SaveOwnershipEdgeRequest
			if err := json.Unmarshal([]byte(`{"payload":{},"effectiveAt":"2026-06-01","extra":true}`), &saveReq); !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("SaveOwnershipEdgeRequest unknown field err = %v, want ErrInvalidInput", err)
			}
			var archReq planning.ArchiveOwnershipEdgeRequest
			if err := json.Unmarshal([]byte(`{"assetRef":"policy:p1","effectiveAt":"2026-06-01","expectedRevision":"1","extra":true}`), &archReq); !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("ArchiveOwnershipEdgeRequest unknown field err = %v, want ErrInvalidInput", err)
			}

			// None of the invalid operations mutated HouseholdState or created revisions.
			if got := mustHouseholdState(t, ctx, h); got.Digest != stateBefore.Digest || got.OwnershipEdges.Count != 0 {
				t.Fatalf("failed edge validations mutated HouseholdState:\nbefore=%+v\nafter=%+v", stateBefore, got)
			}
			assertStoreClean(t, ctx, st)
		})
	}
}

func TestArchiveHouseholdEntityBlockedByActiveOwnershipEdge(t *testing.T) {
	ctx := t.Context()
	for _, backend := range ownershipTestBackends() {
		t.Run(backend.name, func(t *testing.T) {
			h, st := backend.open(t)
			seedFamilyEntities(t, ctx, h)
			seedOwnershipNativeAssets(t, ctx, h)

			// 1. Create an active EstateInstrument referencing elm, alex, ren, jo, kit.
			instEnv, err := h.SaveEstateInstrument(ctx, planning.SaveEstateInstrumentRequest{
				Payload: planning.EstateInstrument{
					ID:          "elm-trust",
					Kind:        planning.EstateInstrumentRevocableTrust,
					SubjectRefs: []planning.AssetRef{"entity:elm"},
					Appointments: []planning.EstateAppointment{
						{Role: planning.EstateRoleGrantor, EntityRef: "entity:alex", Priority: 1},
						{Role: planning.EstateRoleTrustee, EntityRef: "entity:alex", Priority: 1},
					},
				},
				EffectiveAt: "2026-06-01",
			})
			if err != nil {
				t.Fatal(err)
			}

			// 2. Create OwnershipEdges referencing entities across every slot:
			// currentTitling holder, targetTitling holder, custodianRef, primary beneficiary, contingent beneficiary.
			homeEdge, err := h.SaveOwnershipEdge(ctx, planning.SaveOwnershipEdgeRequest{
				Payload: planning.OwnershipEdge{
					AssetRef:       "property:home",
					CurrentTitling: planning.OwnershipTitle{Kind: planning.OwnershipTitleJoint, HolderRefs: []planning.AssetRef{"entity:alex", "entity:ren"}},
					TargetTitling:  planning.OwnershipTitle{Kind: planning.OwnershipTitleTrust, HolderRefs: []planning.AssetRef{"entity:elm"}},
					FundingStatus:  planning.OwnershipFundingPending,
					Owners: []planning.OwnershipShare{
						{EntityRef: "entity:alex", Bps: 5000},
						{EntityRef: "entity:ren", Bps: 5000},
					},
					Beneficiaries: planning.BeneficiaryDesignations{
						Applicability: planning.BeneficiaryApplicabilityDesignated,
						Primary:       []planning.OwnershipShare{{EntityRef: "entity:jo", Bps: 10000}},
						Contingent:    []planning.OwnershipShare{{EntityRef: "entity:est-1", Bps: 10000}},
					},
				},
				EffectiveAt: "2026-06-01",
			})
			if err != nil {
				t.Fatal(err)
			}
			ugmaEdge, err := h.SaveOwnershipEdge(ctx, planning.SaveOwnershipEdgeRequest{
				Payload: planning.OwnershipEdge{
					AssetRef:       "other:kit-ugma",
					CurrentTitling: planning.OwnershipTitle{Kind: planning.OwnershipTitleUGMA, HolderRefs: []planning.AssetRef{"entity:kit"}, CustodianRef: "entity:A%3AB%201"},
					TargetTitling:  planning.OwnershipTitle{Kind: planning.OwnershipTitleUGMA, HolderRefs: []planning.AssetRef{"entity:kit"}, CustodianRef: "entity:A%3AB%201"},
					FundingStatus:  planning.OwnershipFundingIntentionallyOutside,
					Owners:         []planning.OwnershipShare{{EntityRef: "entity:kit", Bps: 10000}},
				},
				EffectiveAt: "2026-06-01",
			})
			if err != nil {
				t.Fatal(err)
			}

			stateBefore := mustHouseholdState(t, ctx, h)

			// Archiving any referenced entity fails with ErrInvalidInput at /id.
			for _, id := range []string{"alex", "ren", "elm", "jo", "est-1", "kit", "A:B 1"} {
				_, err := h.ArchiveHouseholdEntity(ctx, planning.ArchiveHouseholdEntityRequest{
					ID:               id,
					EffectiveAt:      "2026-06-10",
					ExpectedRevision: "1",
				})
				assertOwnershipInvalidPointer(t, err, "/id")
			}

			// Changing entity kind in a way that violates an active OwnershipEdge fails at /payload/kind.
			for _, tc := range []struct {
				id      string
				newKind planning.HouseholdEntityKind
			}{
				{"elm", planning.HouseholdEntityPerson},
				{"ren", planning.HouseholdEntityLLC},
				{"A:B 1", planning.HouseholdEntityTrust},
			} {
				_, err := h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
					Payload:          planning.HouseholdEntity{ID: tc.id, Kind: tc.newKind, DisplayName: "Renamed"},
					EffectiveAt:      "2026-06-10",
					ExpectedRevision: "1",
				})
				assertOwnershipInvalidPointer(t, err, "/payload/kind")
			}

			// First verify failed writes above did NOT mutate HouseholdState.
			if got := mustHouseholdState(t, ctx, h); got.Digest != stateBefore.Digest {
				t.Fatalf("blocked entity archives/kind-changes mutated HouseholdState")
			}

			// Changing kind of an entity only referenced as a beneficiary (jo) is allowed.
			joUpdated, err := h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
				Payload:          planning.HouseholdEntity{ID: "jo", Kind: planning.HouseholdEntityTrust, DisplayName: "Jo Family Trust"},
				EffectiveAt:      "2026-06-11",
				ExpectedRevision: "1",
			})
			if err != nil || joUpdated.Revision != "2" || joUpdated.Payload.Kind != planning.HouseholdEntityTrust {
				t.Fatalf("kind change for beneficiary-only entity jo = (%+v, %v)", joUpdated, err)
			}

			// Archiving the EstateInstrument alone is NOT enough for elm/alex because homeEdge still references them.
			if _, err := h.ArchiveEstateInstrument(ctx, planning.ArchiveEstateInstrumentRequest{
				ID:               "elm-trust",
				EffectiveAt:      "2026-06-15",
				ExpectedRevision: instEnv.Revision,
			}); err != nil {
				t.Fatal(err)
			}
			for _, id := range []string{"elm", "alex"} {
				_, err := h.ArchiveHouseholdEntity(ctx, planning.ArchiveHouseholdEntityRequest{
					ID:               id,
					EffectiveAt:      "2026-06-16",
					ExpectedRevision: "1",
				})
				assertOwnershipInvalidPointer(t, err, "/id")
				if !strings.Contains(err.Error(), "active ownership edge") {
					t.Fatalf("expected active ownership edge error for %s, got: %v", id, err)
				}
			}

			// Once the referencing edges are archived, entity archival succeeds cleanly.
			if _, err := h.ArchiveOwnershipEdge(ctx, planning.ArchiveOwnershipEdgeRequest{
				AssetRef:         "property:home",
				EffectiveAt:      "2026-06-20",
				ExpectedRevision: homeEdge.Revision,
			}); err != nil {
				t.Fatal(err)
			}
			if _, err := h.ArchiveOwnershipEdge(ctx, planning.ArchiveOwnershipEdgeRequest{
				AssetRef:         "other:kit-ugma",
				EffectiveAt:      "2026-06-20",
				ExpectedRevision: ugmaEdge.Revision,
			}); err != nil {
				t.Fatal(err)
			}
			for _, item := range []struct {
				id  string
				rev planning.Revision
			}{
				{"elm", "1"},
				{"alex", "1"},
				{"ren", "1"},
				{"jo", joUpdated.Revision},
				{"est-1", "1"},
				{"kit", "1"},
				{"A:B 1", "1"},
			} {
				archived, err := h.ArchiveHouseholdEntity(ctx, planning.ArchiveHouseholdEntityRequest{
					ID:               item.id,
					EffectiveAt:      "2026-06-21",
					ExpectedRevision: item.rev,
				})
				if err != nil || archived.Status != planning.EnvelopeStatusTombstoned {
					t.Fatalf("ArchiveHouseholdEntity(%s) after edge archive = (%+v, %v)", item.id, archived, err)
				}
			}

			assertStoreClean(t, ctx, st)
		})
	}
}

func TestOwnershipEdgeConcurrencySingleWinner(t *testing.T) {
	ctx := t.Context()
	for _, backend := range ownershipTestBackends() {
		t.Run(backend.name, func(t *testing.T) {
			h, st := backend.open(t)
			seedFamilyEntities(t, ctx, h)
			seedOwnershipNativeAssets(t, ctx, h)

			const workers = 6
			edgeFor := func(verified string) planning.OwnershipEdge {
				return planning.OwnershipEdge{
					AssetRef:       "property:home",
					CurrentTitling: planning.OwnershipTitle{Kind: planning.OwnershipTitleJoint, HolderRefs: []planning.AssetRef{"entity:alex", "entity:ren"}},
					TargetTitling:  planning.OwnershipTitle{Kind: planning.OwnershipTitleTrust, HolderRefs: []planning.AssetRef{"entity:elm"}},
					FundingStatus:  planning.OwnershipFundingPending,
					Owners: []planning.OwnershipShare{
						{EntityRef: "entity:alex", Bps: 5000},
						{EntityRef: "entity:ren", Bps: 5000},
					},
					Beneficiaries: planning.BeneficiaryDesignations{Applicability: planning.BeneficiaryApplicabilityNotApplicable},
					VerifiedAsOf:  verified,
				}
			}

			// 1. Concurrent creates: exactly one winner at rev "1".
			start := make(chan struct{})
			var wg sync.WaitGroup
			errs := make([]error, workers)
			for i := 0; i < workers; i++ {
				wg.Add(1)
				go func(idx int) {
					defer wg.Done()
					<-start
					_, errs[idx] = h.SaveOwnershipEdge(ctx, planning.SaveOwnershipEdgeRequest{
						Payload:     edgeFor("2026-06-01"),
						EffectiveAt: "2026-06-01",
					})
				}(i)
			}
			close(start)
			wg.Wait()

			wins, exists := 0, 0
			for _, err := range errs {
				switch {
				case err == nil:
					wins++
				case errors.Is(err, planning.ErrAlreadyExists):
					exists++
				default:
					t.Fatalf("unexpected concurrent create error: %v", err)
				}
			}
			if wins != 1 || exists != workers-1 {
				t.Fatalf("concurrent create wins=%d exists=%d, want 1 and %d", wins, exists, workers-1)
			}

			// 2. Concurrent replaces at rev "1": exactly one winner at rev "2".
			start2 := make(chan struct{})
			errs2 := make([]error, workers)
			for i := 0; i < workers; i++ {
				wg.Add(1)
				go func(idx int) {
					defer wg.Done()
					<-start2
					_, errs2[idx] = h.SaveOwnershipEdge(ctx, planning.SaveOwnershipEdgeRequest{
						Payload:          edgeFor("2026-06-15"),
						EffectiveAt:      "2026-06-15",
						ExpectedRevision: "1",
					})
				}(i)
			}
			close(start2)
			wg.Wait()

			wins2, conflicts2 := 0, 0
			for _, err := range errs2 {
				switch {
				case err == nil:
					wins2++
				case errors.Is(err, planning.ErrRevisionConflict):
					conflicts2++
				default:
					t.Fatalf("unexpected concurrent replace error: %v", err)
				}
			}
			if wins2 != 1 || conflicts2 != workers-1 {
				t.Fatalf("concurrent replace wins=%d conflicts=%d, want 1 and %d", wins2, conflicts2, workers-1)
			}

			// 3. Stale loser reads rev "2" and retries cleanly -> rev "3".
			cur, err := h.GetOwnershipEdge(ctx, "property:home")
			if err != nil || cur.Revision != "2" {
				t.Fatalf("GetOwnershipEdge after concurrent replace = (%+v, %v)", cur, err)
			}
			retried, err := h.SaveOwnershipEdge(ctx, planning.SaveOwnershipEdgeRequest{
				Payload: planning.OwnershipEdge{
					AssetRef:       "property:home",
					CurrentTitling: planning.OwnershipTitle{Kind: planning.OwnershipTitleTrust, HolderRefs: []planning.AssetRef{"entity:elm"}},
					TargetTitling:  planning.OwnershipTitle{Kind: planning.OwnershipTitleTrust, HolderRefs: []planning.AssetRef{"entity:elm"}},
					FundingStatus:  planning.OwnershipFundingFunded,
					Owners:         []planning.OwnershipShare{{EntityRef: "entity:elm", Bps: 10000}},
					Beneficiaries:  planning.BeneficiaryDesignations{Applicability: planning.BeneficiaryApplicabilityNotApplicable},
					VerifiedAsOf:   "2026-06-20",
				},
				EffectiveAt:      "2026-06-20",
				ExpectedRevision: cur.Revision,
			})
			if err != nil || retried.Revision != "3" {
				t.Fatalf("stale retry = (%+v, %v)", retried, err)
			}

			// 4. Concurrent replace vs archive at rev "3": exactly one winner at rev "4".
			start3 := make(chan struct{})
			var replaceErr, archiveErr error
			wg.Add(2)
			go func() {
				defer wg.Done()
				<-start3
				_, replaceErr = h.SaveOwnershipEdge(ctx, planning.SaveOwnershipEdgeRequest{
					Payload:          retried.Payload,
					EffectiveAt:      "2026-06-25",
					ExpectedRevision: "3",
				})
			}()
			go func() {
				defer wg.Done()
				<-start3
				_, archiveErr = h.ArchiveOwnershipEdge(ctx, planning.ArchiveOwnershipEdgeRequest{
					AssetRef:         "property:home",
					EffectiveAt:      "2026-06-25",
					ExpectedRevision: "3",
				})
			}()
			close(start3)
			wg.Wait()

			win3 := 0
			for _, err := range []error{replaceErr, archiveErr} {
				if err == nil {
					win3++
				} else if !errors.Is(err, planning.ErrRevisionConflict) && !errors.Is(err, planning.ErrNotFound) {
					t.Fatalf("unexpected concurrent replace/archive error: %v", err)
				}
			}
			if win3 != 1 {
				t.Fatalf("expected exactly 1 winner between replace (%v) and archive (%v)", replaceErr, archiveErr)
			}

			revs := readOwnershipRevisions[planning.OwnershipEdge](t, ctx, st, "v1/ownershipedgerev", "property:home")
			if len(revs) != 4 {
				t.Fatalf("expected 4 immutable revisions, got %d", len(revs))
			}
			assertStoreClean(t, ctx, st)
		})
	}
}

func TestOwnershipEdgeFailClosedFutureSchemaVersion(t *testing.T) {
	ctx := t.Context()
	for _, backend := range ownershipTestBackends() {
		t.Run(backend.name, func(t *testing.T) {
			h, st := backend.open(t)
			seedFamilyEntities(t, ctx, h)

			futureEnv := `{"schemaVersion":99,"revision":"1","status":"active","effectiveAt":"2026-06-01","recordedAt":"2026-06-01T00:00:00Z","payload":{"assetRef":"policy:future-1","currentTitling":{"kind":"individual","holderRefs":["entity:alex"]},"targetTitling":{"kind":"individual","holderRefs":["entity:alex"]},"fundingStatus":"intentionally_outside","owners":[{"entityRef":"entity:alex","bps":10000}]}}`
			rowBytes, err := json.Marshal(storage.RevisionRecord{Revision: 1, Envelope: futureEnv})
			if err != nil {
				t.Fatal(err)
			}

			// 1. Future schema in current v1/ownershipedge -> fail closed on Get, List, Save, Archive.
			if err := st.Update(ctx, func(w household.Writer) error {
				return w.Put(storage.K("ownershipedge", "policy:future-1"), rowBytes)
			}); err != nil {
				t.Fatal(err)
			}
			if _, err := h.GetOwnershipEdge(ctx, "policy:future-1"); !errors.Is(err, planning.ErrUnsupportedSchemaVersion) {
				t.Fatalf("GetOwnershipEdge(v99) err = %v, want ErrUnsupportedSchemaVersion", err)
			}
			if _, err := h.ListOwnershipEdges(ctx); !errors.Is(err, planning.ErrUnsupportedSchemaVersion) {
				t.Fatalf("ListOwnershipEdges(v99) err = %v, want ErrUnsupportedSchemaVersion", err)
			}
			if _, err := h.SaveOwnershipEdge(ctx, planning.SaveOwnershipEdgeRequest{
				Payload: planning.OwnershipEdge{
					AssetRef:       "policy:future-1",
					CurrentTitling: planning.OwnershipTitle{Kind: planning.OwnershipTitleIndividual, HolderRefs: []planning.AssetRef{"entity:alex"}},
					TargetTitling:  planning.OwnershipTitle{Kind: planning.OwnershipTitleIndividual, HolderRefs: []planning.AssetRef{"entity:alex"}},
					FundingStatus:  planning.OwnershipFundingIntentionallyOutside,
					Owners:         []planning.OwnershipShare{{EntityRef: "entity:alex", Bps: 10000}},
				},
				EffectiveAt:      "2026-06-02",
				ExpectedRevision: "1",
			}); !errors.Is(err, planning.ErrUnsupportedSchemaVersion) {
				t.Fatalf("SaveOwnershipEdge(v99) err = %v, want ErrUnsupportedSchemaVersion", err)
			}
			if _, err := h.ArchiveOwnershipEdge(ctx, planning.ArchiveOwnershipEdgeRequest{
				AssetRef:         "policy:future-1",
				EffectiveAt:      "2026-06-02",
				ExpectedRevision: "1",
			}); !errors.Is(err, planning.ErrUnsupportedSchemaVersion) {
				t.Fatalf("ArchiveOwnershipEdge(v99) err = %v, want ErrUnsupportedSchemaVersion", err)
			}

			// 2. Future schema in revision history only (archived key) -> Save create fails closed.
			futureHist := `{"schemaVersion":99,"revision":"1","status":"tombstoned","effectiveAt":"2026-06-01","recordedAt":"2026-06-01T00:00:00Z","payload":{"assetRef":"policy:future-hist"}}`
			histBytes, err := json.Marshal(storage.RevisionRecord{Revision: 1, Envelope: futureHist})
			if err != nil {
				t.Fatal(err)
			}
			if err := st.Update(ctx, func(w household.Writer) error {
				return w.Put(storage.K("ownershipedgerev", "policy:future-hist", storage.FormatRevisionKey(1)), histBytes)
			}); err != nil {
				t.Fatal(err)
			}
			if _, err := h.SaveOwnershipEdge(ctx, planning.SaveOwnershipEdgeRequest{
				Payload: planning.OwnershipEdge{
					AssetRef:       "policy:future-hist",
					CurrentTitling: planning.OwnershipTitle{Kind: planning.OwnershipTitleIndividual, HolderRefs: []planning.AssetRef{"entity:alex"}},
					TargetTitling:  planning.OwnershipTitle{Kind: planning.OwnershipTitleIndividual, HolderRefs: []planning.AssetRef{"entity:alex"}},
					FundingStatus:  planning.OwnershipFundingIntentionallyOutside,
					Owners:         []planning.OwnershipShare{{EntityRef: "entity:alex", Bps: 10000}},
				},
				EffectiveAt: "2026-06-02",
			}); !errors.Is(err, planning.ErrUnsupportedSchemaVersion) {
				t.Fatalf("SaveOwnershipEdge(v99 history) err = %v, want ErrUnsupportedSchemaVersion", err)
			}
		})
	}
}

func TestOwnershipEdgeNativeInsurancePolicyTargetGuard(t *testing.T) {
	ctx := t.Context()
	for _, backend := range ownershipTestBackends() {
		t.Run(backend.name, func(t *testing.T) {
			h, st := backend.open(t)
			if _, err := h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
				Payload:     planning.HouseholdEntity{ID: "alex", Kind: planning.HouseholdEntityPerson, DisplayName: "Alex"},
				EffectiveAt: "2026-06-01",
			}); err != nil {
				t.Fatal(err)
			}

			// Create active native InsurancePolicy -> SaveOwnershipEdge succeeds.
			activePol, err := h.SaveInsurancePolicy(ctx, planning.SaveInsurancePolicyRequest{
				Payload: planning.InsurancePolicy{
					ID:              "umb-active",
					Kind:            planning.InsurancePolicyUmbrella,
					Carrier:         "Shield Mutual",
					PolicyNumber:    "U-1",
					InsuredEntityID: "alex",
					OwnerEntityID:   "alex",
					CoverageAmount:  planning.USDFromCents(200000000),
					Deductible:      planning.USDFromCents(0),
					AnnualPremium:   planning.USDFromCents(50000),
					RenewalDate:     "2027-06-01",
				},
				EffectiveAt: "2026-06-01",
			})
			if err != nil {
				t.Fatalf("SaveInsurancePolicy(active): %v", err)
			}
			if _, err := h.SaveOwnershipEdge(ctx, planning.SaveOwnershipEdgeRequest{
				Payload: planning.OwnershipEdge{
					AssetRef:       "policy:" + planning.AssetRef(activePol.Payload.ID),
					CurrentTitling: planning.OwnershipTitle{Kind: planning.OwnershipTitleIndividual, HolderRefs: []planning.AssetRef{"entity:alex"}},
					TargetTitling:  planning.OwnershipTitle{Kind: planning.OwnershipTitleIndividual, HolderRefs: []planning.AssetRef{"entity:alex"}},
					FundingStatus:  planning.OwnershipFundingIntentionallyOutside,
					Owners:         []planning.OwnershipShare{{EntityRef: "entity:alex", Bps: 10000}},
				},
				EffectiveAt: "2026-06-01",
			}); err != nil {
				t.Fatalf("SaveOwnershipEdge(active native policy): %v", err)
			}

			// Create and archive native InsurancePolicy -> SaveOwnershipEdge fails at /payload/assetRef with 0 mutations.
			archPol, err := h.SaveInsurancePolicy(ctx, planning.SaveInsurancePolicyRequest{
				Payload: planning.InsurancePolicy{
					ID:              "umb-archived",
					Kind:            planning.InsurancePolicyUmbrella,
					Carrier:         "Shield Mutual",
					PolicyNumber:    "U-2",
					InsuredEntityID: "alex",
					OwnerEntityID:   "alex",
					CoverageAmount:  planning.USDFromCents(100000000),
					Deductible:      planning.USDFromCents(0),
					AnnualPremium:   planning.USDFromCents(35000),
					RenewalDate:     "2027-06-01",
				},
				EffectiveAt: "2026-06-01",
			})
			if err != nil {
				t.Fatalf("SaveInsurancePolicy(to-archive): %v", err)
			}
			if _, err := h.ArchiveInsurancePolicy(ctx, planning.ArchiveInsurancePolicyRequest{
				ID:               "umb-archived",
				EffectiveAt:      "2026-06-02",
				ExpectedRevision: archPol.Revision,
			}); err != nil {
				t.Fatalf("ArchiveInsurancePolicy: %v", err)
			}
			edgesBefore := countCollectionRows(t, st, "v1/ownershipedge")
			edgeRevsBefore := countCollectionRows(t, st, "v1/ownershipedgerev")
			_, err = h.SaveOwnershipEdge(ctx, planning.SaveOwnershipEdgeRequest{
				Payload: planning.OwnershipEdge{
					AssetRef:       "policy:umb-archived",
					CurrentTitling: planning.OwnershipTitle{Kind: planning.OwnershipTitleIndividual, HolderRefs: []planning.AssetRef{"entity:alex"}},
					TargetTitling:  planning.OwnershipTitle{Kind: planning.OwnershipTitleIndividual, HolderRefs: []planning.AssetRef{"entity:alex"}},
					FundingStatus:  planning.OwnershipFundingIntentionallyOutside,
					Owners:         []planning.OwnershipShare{{EntityRef: "entity:alex", Bps: 10000}},
				},
				EffectiveAt: "2026-06-03",
			})
			assertOwnershipInvalidPointer(t, err, "/payload/assetRef")
			if countCollectionRows(t, st, "v1/ownershipedge") != edgesBefore || countCollectionRows(t, st, "v1/ownershipedgerev") != edgeRevsBefore {
				t.Fatal("failed SaveOwnershipEdge on archived native policy mutated store")
			}

			// External declared policy:* refs (slug and non-slug) with no archived native policy remain accepted.
			for _, ref := range []planning.AssetRef{"policy:declared-ext-1", "policy:External%2FPol%2399"} {
				if _, err := h.SaveOwnershipEdge(ctx, planning.SaveOwnershipEdgeRequest{
					Payload: planning.OwnershipEdge{
						AssetRef:       ref,
						CurrentTitling: planning.OwnershipTitle{Kind: planning.OwnershipTitleIndividual, HolderRefs: []planning.AssetRef{"entity:alex"}},
						TargetTitling:  planning.OwnershipTitle{Kind: planning.OwnershipTitleIndividual, HolderRefs: []planning.AssetRef{"entity:alex"}},
						FundingStatus:  planning.OwnershipFundingIntentionallyOutside,
						Owners:         []planning.OwnershipShare{{EntityRef: "entity:alex", Bps: 10000}},
					},
					EffectiveAt: "2026-06-03",
				}); err != nil {
					t.Fatalf("SaveOwnershipEdge(external %s): %v", ref, err)
				}
			}
		})
	}
}
