package planning_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/storage"
	"github.com/KameronKales/planfi-cli/planning"
)

func saveAuditEntity(t *testing.T, ctx context.Context, h *planning.Household, id string, kind planning.HouseholdEntityKind, name string) {
	t.Helper()
	if _, err := h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
		EffectiveAt: "2026-06-01",
		Payload: planning.HouseholdEntity{
			ID:          id,
			Kind:        kind,
			DisplayName: name,
		},
	}); err != nil {
		t.Fatalf("SaveHouseholdEntity(%s): %v", id, err)
	}
}

func seedAuditBaseEntities(t *testing.T, ctx context.Context, h *planning.Household) {
	t.Helper()
	saveAuditEntity(t, ctx, h, "alex", planning.HouseholdEntityPerson, "Alex Rivera")
	saveAuditEntity(t, ctx, h, "ren", planning.HouseholdEntityPerson, "Ren Rivera")
	saveAuditEntity(t, ctx, h, "kit", planning.HouseholdEntityPerson, "Kit Rivera")
	saveAuditEntity(t, ctx, h, "jo", planning.HouseholdEntityPerson, "Jo Patel")
	saveAuditEntity(t, ctx, h, "elm", planning.HouseholdEntityTrust, "Elm Family Revocable Trust")
	saveAuditEntity(t, ctx, h, "oak-llc", planning.HouseholdEntityLLC, "Oak Holdings LLC")
	saveAuditEntity(t, ctx, h, "alex-estate", planning.HouseholdEntityEstate, "Estate of Alex Rivera")
}

func saveAuditAccount(t *testing.T, ctx context.Context, h *planning.Household, id, kind string, balance planning.Balance) planning.InvestmentAccountDetail {
	t.Helper()
	asOf := ""
	if _, known := balance.Value(); known {
		asOf = "2026-06-01"
	}
	detail, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID:          id,
			Name:        "Account " + id,
			Owners:      []string{"Legacy Owner Label"},
			Institution: "Example Custody",
			Kind:        kind,
			AsOf:        asOf,
			Balance:     balance,
		},
	})
	if err != nil {
		t.Fatalf("SaveInvestmentAccount(%s): %v", id, err)
	}
	return detail
}

func saveAuditProperty(t *testing.T, ctx context.Context, h *planning.Household, id string) planning.RealEstatePropertyRecord {
	t.Helper()
	rec, err := h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{
		Property: planning.RealEstateProperty{
			ID:                        id,
			Name:                      "Property " + id,
			Kind:                      "primary_residence",
			Owner:                     "Legacy Owner Label",
			PurchaseDate:              "2020-05-01",
			PurchasePrice:             planning.USDFromCents(65000000),
			PrimaryResidenceStartDate: "2020-05-01",
			PrimaryResidenceEndDate:   "2026-06-01",
		},
	})
	if err != nil {
		t.Fatalf("SaveRealEstateProperty(%s): %v", id, err)
	}
	return rec
}

func saveAuditGrant(t *testing.T, ctx context.Context, h *planning.Household, id string) planning.EquityGrantRecord {
	t.Helper()
	shares100, err := planning.ParseShareQuantity("100")
	if err != nil {
		t.Fatalf("ParseShareQuantity: %v", err)
	}
	rec, err := h.SaveEquityGrant(ctx, planning.SaveEquityGrantRequest{
		Grant: planning.EquityGrant{
			ID:          id,
			Symbol:      "ACME",
			Kind:        "rsu",
			Owner:       "Legacy Owner Label",
			GrantDate:   "2025-01-15",
			TotalShares: shares100,
			VestingSchedule: []planning.EquityVestTranche{
				{ID: "t1", VestDate: "2026-01-15", Shares: shares100},
			},
		},
	})
	if err != nil {
		t.Fatalf("SaveEquityGrant(%s): %v", id, err)
	}
	return rec
}

func makeRawOwnershipEnvelopeRow(t *testing.T, schemaVersion int, rev int64, payloadJSON string) []byte {
	t.Helper()
	envJSON, err := storage.EncodeEnvelope(storage.VersionedEnvelope[json.RawMessage]{
		SchemaVersion: schemaVersion,
		Revision:      planning.RevisionFromInt64(rev).String(),
		Status:        storage.EnvelopeStatusActive,
		EffectiveAt:   "2026-06-01",
		RecordedAt:    "2026-06-01T00:00:00Z",
		Payload:       json.RawMessage(payloadJSON),
	})
	if err != nil {
		t.Fatalf("EncodeEnvelope: %v", err)
	}
	rowBytes, err := json.Marshal(storage.RevisionRecord{
		Revision: rev,
		Envelope: string(envJSON),
	})
	if err != nil {
		t.Fatalf("Marshal RevisionRecord: %v", err)
	}
	return rowBytes
}

func TestAuditHouseholdOwnershipEmptyAndScopeAccounting(t *testing.T) {
	ctx := context.Background()
	for _, backend := range ownershipTestBackends() {
		t.Run(backend.name, func(t *testing.T) {
			h, st := backend.open(t)

			// 1. Completely empty household -> {complete:false, assetsReviewed:0, findings:[]}.
			res, err := h.AuditHouseholdOwnership(ctx, planning.OwnershipAuditRequest{})
			if err != nil {
				t.Fatalf("AuditHouseholdOwnership(empty): %v", err)
			}
			raw, err := json.Marshal(res)
			if err != nil {
				t.Fatalf("Marshal empty audit: %v", err)
			}
			wantEmptyJSON := `{"complete":false,"assetsReviewed":0,"findings":[]}`
			if string(raw) != wantEmptyJSON {
				t.Fatalf("empty audit JSON = %s, want %s", raw, wantEmptyJSON)
			}

			// 2. Entities + estate instrument without assets or edges still yields empty scope.
			seedAuditBaseEntities(t, ctx, h)
			if _, err := h.SaveEstateInstrument(ctx, planning.SaveEstateInstrumentRequest{
				EffectiveAt: "2026-06-01",
				Payload: planning.EstateInstrument{
					ID:          "elm-trust",
					Kind:        planning.EstateInstrumentRevocableTrust,
					SubjectRefs: []planning.AssetRef{"entity:elm"},
					Appointments: []planning.EstateAppointment{
						{Role: planning.EstateRoleGrantor, EntityRef: "entity:alex", Priority: 1},
						{Role: planning.EstateRoleTrustee, EntityRef: "entity:alex", Priority: 1},
					},
				},
			}); err != nil {
				t.Fatalf("SaveEstateInstrument: %v", err)
			}
			res, err = h.AuditHouseholdOwnership(ctx, planning.OwnershipAuditRequest{})
			if err != nil {
				t.Fatalf("AuditHouseholdOwnership(entities-only): %v", err)
			}
			if res.Complete || res.AssetsReviewed != 0 || len(res.Findings) != 0 {
				t.Fatalf("entities-only audit = %+v, want {false, 0, []}", res)
			}

			// 3. Mixed scope: covered native assets (including legacy escaped ID), uncovered native
			// assets, declared assets, archived native assets without edges (excluded), and archived
			// native assets with active edges (retained with unresolved_asset).
			saveAuditAccount(t, ctx, h, "broker-covered", "brokerage", planning.KnownBalance(planning.USDFromCents(100000)))
			saveAuditAccount(t, ctx, h, "A:B 1", "brokerage", planning.KnownBalance(planning.USDFromCents(0)))
			saveAuditAccount(t, ctx, h, "acct-uncovered", "brokerage", planning.KnownBalance(planning.USDFromCents(0)))
			archivedNoEdge := saveAuditAccount(t, ctx, h, "acct-arch-no-edge", "brokerage", planning.KnownBalance(planning.USDFromCents(0)))
			if _, err := h.ArchiveInvestmentAccount(ctx, archivedNoEdge.Account.ID, archivedNoEdge.Revision); err != nil {
				t.Fatalf("ArchiveInvestmentAccount(no-edge): %v", err)
			}
			archivedWithEdge := saveAuditAccount(t, ctx, h, "acct-arch-edge", "brokerage", planning.KnownBalance(planning.USDFromCents(500)))

			saveAuditProperty(t, ctx, h, "home-covered")
			saveAuditProperty(t, ctx, h, "cabin-uncovered")
			archivedProp := saveAuditProperty(t, ctx, h, "old-home")

			saveAuditGrant(t, ctx, h, "rsu-covered")
			saveAuditGrant(t, ctx, h, "rsu-uncovered")
			archivedGrant := saveAuditGrant(t, ctx, h, "rsu-archived")

			trustTitle := planning.OwnershipTitle{Kind: planning.OwnershipTitleTrust, HolderRefs: []planning.AssetRef{"entity:elm"}}
			trustOwners := []planning.OwnershipShare{{EntityRef: "entity:elm", Bps: 10000}}
			cleanNotApp := planning.BeneficiaryDesignations{Applicability: planning.BeneficiaryApplicabilityNotApplicable}

			for _, ref := range []planning.AssetRef{
				"account:broker-covered",
				"account:A%3AB%201",
				"account:acct-arch-edge",
				"property:home-covered",
				"property:old-home",
				"grant:rsu-covered",
				"grant:rsu-archived",
				"policy:life-1",
				"other:art-1",
			} {
				if _, err := h.SaveOwnershipEdge(ctx, planning.SaveOwnershipEdgeRequest{
					EffectiveAt: "2026-06-01",
					Payload: planning.OwnershipEdge{
						AssetRef:         ref,
						CurrentTitling:   trustTitle,
						TargetTitling:    trustTitle,
						FundingStatus:    planning.OwnershipFundingFunded,
						Owners:           trustOwners,
						Beneficiaries:    cleanNotApp,
						TransferEvidence: planning.TransferEvidenceNone,
						VerifiedAsOf:     "2026-06-01",
					},
				}); err != nil {
					t.Fatalf("SaveOwnershipEdge(%s): %v", ref, err)
				}
			}

			// Now archive the three native targets that already have active edges.
			if _, err := h.ArchiveInvestmentAccount(ctx, archivedWithEdge.Account.ID, archivedWithEdge.Revision); err != nil {
				t.Fatalf("ArchiveInvestmentAccount(with-edge): %v", err)
			}
			if _, err := h.ArchiveRealEstateProperty(ctx, archivedProp.Property.ID, archivedProp.Revision); err != nil {
				t.Fatalf("ArchiveRealEstateProperty(old-home): %v", err)
			}
			if _, err := h.ArchiveEquityGrant(ctx, archivedGrant.Grant.ID, archivedGrant.Revision); err != nil {
				t.Fatalf("ArchiveEquityGrant(rsu-archived): %v", err)
			}

			stateBefore := mustHouseholdState(t, ctx, h)

			res, err = h.AuditHouseholdOwnership(ctx, planning.OwnershipAuditRequest{})
			if err != nil {
				t.Fatalf("AuditHouseholdOwnership(mixed): %v", err)
			}

			// Distinct scope count = 9 active edges + 3 uncovered active native assets = 12.
			// acct-arch-no-edge is excluded because it is archived and has no active edge.
			if res.AssetsReviewed != 12 {
				t.Fatalf("AssetsReviewed = %d, want 12 (findings=%+v)", res.AssetsReviewed, res.Findings)
			}
			if res.Complete {
				t.Fatalf("Complete = true, want false")
			}

			wantFindings := []planning.OwnershipAuditFinding{
				{Ref: "account:acct-arch-edge", Code: planning.OwnershipFindingUnresolvedAsset, Path: "/assetRef"},
				{Ref: "account:acct-uncovered", Code: planning.OwnershipFindingMissingEdge, Path: ""},
				{Ref: "grant:rsu-archived", Code: planning.OwnershipFindingUnresolvedAsset, Path: "/assetRef"},
				{Ref: "grant:rsu-uncovered", Code: planning.OwnershipFindingMissingEdge, Path: ""},
				{Ref: "property:cabin-uncovered", Code: planning.OwnershipFindingMissingEdge, Path: ""},
				{Ref: "property:old-home", Code: planning.OwnershipFindingUnresolvedAsset, Path: "/assetRef"},
			}
			if !reflect.DeepEqual(res.Findings, wantFindings) {
				t.Fatalf("Findings = %+v,\nwant     = %+v", res.Findings, wantFindings)
			}

			// Verify audit is strictly read-only.
			stateAfter := mustHouseholdState(t, ctx, h)
			if !reflect.DeepEqual(stateBefore, stateAfter) {
				t.Fatalf("HouseholdState mutated across AuditHouseholdOwnership:\nbefore=%+v\nafter=%+v", stateBefore, stateAfter)
			}
			assertStoreClean(t, ctx, st)
		})
	}
}

func TestAuditHouseholdOwnershipAC2JointTrustDeedTransition(t *testing.T) {
	ctx := context.Background()
	for _, backend := range ownershipTestBackends() {
		t.Run(backend.name, func(t *testing.T) {
			h, st := backend.open(t)
			seedAuditBaseEntities(t, ctx, h)
			saveAuditProperty(t, ctx, h, "home")

			// Record the joint revocable trust instrument with co-grantors, co-trustees, and successor trustee.
			trustInst, err := h.SaveEstateInstrument(ctx, planning.SaveEstateInstrumentRequest{
				EffectiveAt: "2026-06-01",
				Payload: planning.EstateInstrument{
					ID:          "elm-trust",
					Kind:        planning.EstateInstrumentRevocableTrust,
					SubjectRefs: []planning.AssetRef{"entity:elm"},
					Appointments: []planning.EstateAppointment{
						{Role: planning.EstateRoleGrantor, EntityRef: "entity:alex", Priority: 1},
						{Role: planning.EstateRoleGrantor, EntityRef: "entity:ren", Priority: 1},
						{Role: planning.EstateRoleTrustee, EntityRef: "entity:alex", Priority: 1},
						{Role: planning.EstateRoleTrustee, EntityRef: "entity:ren", Priority: 1},
						{Role: planning.EstateRoleSuccessorTrustee, EntityRef: "entity:jo", Priority: 2},
					},
				},
			})
			if err != nil {
				t.Fatalf("SaveEstateInstrument(elm-trust): %v", err)
			}

			// June 1, 2026: deed still lists Alex and Ren (5000 + 5000), target is Elm Trust,
			// with verified survivorship and beneficiaries not_applicable.
			edgeRev1, err := h.SaveOwnershipEdge(ctx, planning.SaveOwnershipEdgeRequest{
				EffectiveAt: "2026-06-01",
				Payload: planning.OwnershipEdge{
					AssetRef: "property:home",
					CurrentTitling: planning.OwnershipTitle{
						Kind:       planning.OwnershipTitleJoint,
						HolderRefs: []planning.AssetRef{"entity:alex", "entity:ren"},
					},
					TargetTitling: planning.OwnershipTitle{
						Kind:       planning.OwnershipTitleTrust,
						HolderRefs: []planning.AssetRef{"entity:elm"},
					},
					FundingStatus: planning.OwnershipFundingPending,
					Owners: []planning.OwnershipShare{
						{EntityRef: "entity:alex", Bps: 5000},
						{EntityRef: "entity:ren", Bps: 5000},
					},
					Beneficiaries: planning.BeneficiaryDesignations{
						Applicability: planning.BeneficiaryApplicabilityNotApplicable,
					},
					TransferEvidence: planning.TransferEvidenceSurvivorship,
					VerifiedAsOf:     "2026-06-01",
				},
			})
			if err != nil {
				t.Fatalf("SaveOwnershipEdge(june-1): %v", err)
			}

			// June 1 audit matches the PRD worked example exactly:
			// complete:true, assetsReviewed:1, one pending_trust_retitling at /currentTitling.
			june1Audit, err := h.AuditHouseholdOwnership(ctx, planning.OwnershipAuditRequest{})
			if err != nil {
				t.Fatalf("AuditHouseholdOwnership(june-1): %v", err)
			}
			rawJune1, err := json.Marshal(june1Audit)
			if err != nil {
				t.Fatalf("Marshal june1Audit: %v", err)
			}
			wantJune1 := `{"complete":true,"assetsReviewed":1,"findings":[{"ref":"property:home","code":"pending_trust_retitling","path":"/currentTitling"}]}`
			if string(rawJune1) != wantJune1 {
				t.Fatalf("June 1 audit JSON = %s, want %s", rawJune1, wantJune1)
			}

			// Updating trustee appointments or adding a will/POA must NEVER clear pending_trust_retitling.
			if _, err := h.SaveEstateInstrument(ctx, planning.SaveEstateInstrumentRequest{
				EffectiveAt:      "2026-06-01",
				ExpectedRevision: trustInst.Revision,
				Payload: planning.EstateInstrument{
					ID:          "elm-trust",
					Kind:        planning.EstateInstrumentRevocableTrust,
					SubjectRefs: []planning.AssetRef{"entity:elm"},
					Appointments: []planning.EstateAppointment{
						{Role: planning.EstateRoleGrantor, EntityRef: "entity:alex", Priority: 1},
						{Role: planning.EstateRoleGrantor, EntityRef: "entity:ren", Priority: 1},
						{Role: planning.EstateRoleTrustee, EntityRef: "entity:alex", Priority: 1},
						{Role: planning.EstateRoleTrustee, EntityRef: "entity:ren", Priority: 1},
						{Role: planning.EstateRoleTrustee, EntityRef: "entity:jo", Priority: 1},
					},
				},
			}); err != nil {
				t.Fatalf("SaveEstateInstrument(update-trustee): %v", err)
			}
			stillPending, err := h.AuditHouseholdOwnership(ctx, planning.OwnershipAuditRequest{})
			if err != nil {
				t.Fatalf("AuditHouseholdOwnership(after-trustee-edit): %v", err)
			}
			if !reflect.DeepEqual(stillPending, june1Audit) {
				t.Fatalf("trustee appointment changed audit result: got %+v, want %+v", stillPending, june1Audit)
			}

			// June 2, 2026: family verifies recorded deed to Elm Trust (10000 bps) with status funded.
			if _, err := h.SaveOwnershipEdge(ctx, planning.SaveOwnershipEdgeRequest{
				EffectiveAt:      "2026-06-02",
				ExpectedRevision: edgeRev1.Revision,
				Payload: planning.OwnershipEdge{
					AssetRef: "property:home",
					CurrentTitling: planning.OwnershipTitle{
						Kind:       planning.OwnershipTitleTrust,
						HolderRefs: []planning.AssetRef{"entity:elm"},
					},
					TargetTitling: planning.OwnershipTitle{
						Kind:       planning.OwnershipTitleTrust,
						HolderRefs: []planning.AssetRef{"entity:elm"},
					},
					FundingStatus: planning.OwnershipFundingFunded,
					Owners: []planning.OwnershipShare{
						{EntityRef: "entity:elm", Bps: 10000},
					},
					Beneficiaries: planning.BeneficiaryDesignations{
						Applicability: planning.BeneficiaryApplicabilityNotApplicable,
					},
					TransferEvidence: planning.TransferEvidenceSurvivorship,
					VerifiedAsOf:     "2026-06-02",
				},
			}); err != nil {
				t.Fatalf("SaveOwnershipEdge(june-2): %v", err)
			}

			june2Audit, err := h.AuditHouseholdOwnership(ctx, planning.OwnershipAuditRequest{})
			if err != nil {
				t.Fatalf("AuditHouseholdOwnership(june-2): %v", err)
			}
			rawJune2, err := json.Marshal(june2Audit)
			if err != nil {
				t.Fatalf("Marshal june2Audit: %v", err)
			}
			wantJune2 := `{"complete":true,"assetsReviewed":1,"findings":[]}`
			if string(rawJune2) != wantJune2 {
				t.Fatalf("June 2 audit JSON = %s, want %s", rawJune2, wantJune2)
			}

			// Revision 1 still preserves pending while revision 2 records funded.
			revs := readOwnershipRevisions[planning.OwnershipEdge](t, ctx, st, "v1/ownershipedgerev", "property:home")
			if len(revs) != 2 {
				t.Fatalf("revision count = %d, want 2", len(revs))
			}
			if revs[0].Payload.FundingStatus != planning.OwnershipFundingPending || revs[0].EffectiveAt != "2026-06-01" {
				t.Fatalf("rev 1 = %+v, want pending on 2026-06-01", revs[0])
			}
			if revs[1].Payload.FundingStatus != planning.OwnershipFundingFunded || revs[1].EffectiveAt != "2026-06-02" {
				t.Fatalf("rev 2 = %+v, want funded on 2026-06-02", revs[1])
			}
			assertStoreClean(t, ctx, st)
		})
	}
}

func TestAuditHouseholdOwnershipAC2ExactBasisPointBoundaries(t *testing.T) {
	ctx := context.Background()
	for _, backend := range ownershipTestBackends() {
		t.Run(backend.name, func(t *testing.T) {
			h, st := backend.open(t)
			seedAuditBaseEntities(t, ctx, h)

			// Baseline: policy:life-1 with 3333 + 3333 + 3334 = 10000 primary and 10000 contingent to jo.
			baseline := planning.OwnershipEdge{
				AssetRef: "policy:life-1",
				CurrentTitling: planning.OwnershipTitle{
					Kind:       planning.OwnershipTitleIndividual,
					HolderRefs: []planning.AssetRef{"entity:alex"},
				},
				TargetTitling: planning.OwnershipTitle{
					Kind:       planning.OwnershipTitleIndividual,
					HolderRefs: []planning.AssetRef{"entity:alex"},
				},
				FundingStatus: planning.OwnershipFundingIntentionallyOutside,
				Owners:        []planning.OwnershipShare{{EntityRef: "entity:alex", Bps: 10000}},
				Beneficiaries: planning.BeneficiaryDesignations{
					Applicability: planning.BeneficiaryApplicabilityDesignated,
					Primary: []planning.OwnershipShare{
						{EntityRef: "entity:ren", Bps: 3333},
						{EntityRef: "entity:kit", Bps: 3333},
						{EntityRef: "entity:elm", Bps: 3334},
					},
					Contingent: []planning.OwnershipShare{
						{EntityRef: "entity:jo", Bps: 10000},
					},
				},
				VerifiedAsOf: "2026-06-01",
			}
			if _, err := h.SaveOwnershipEdge(ctx, planning.SaveOwnershipEdgeRequest{
				EffectiveAt: "2026-06-01",
				Payload:     baseline,
			}); err != nil {
				t.Fatalf("SaveOwnershipEdge(baseline): %v", err)
			}

			res, err := h.AuditHouseholdOwnership(ctx, planning.OwnershipAuditRequest{})
			if err != nil {
				t.Fatalf("AuditHouseholdOwnership(baseline): %v", err)
			}
			if !res.Complete || res.AssetsReviewed != 1 || len(res.Findings) != 0 {
				t.Fatalf("baseline audit = %+v, want complete with 0 findings", res)
			}

			// Verify 9999/10001 and invalid share boundaries fail per group at SaveOwnershipEdge without writing.
			saveCases := []struct {
				name    string
				mutate  func(e *planning.OwnershipEdge)
				wantPtr string
			}{
				{
					name: "primary_9999",
					mutate: func(e *planning.OwnershipEdge) {
						e.AssetRef = "policy:bad-p-9999"
						e.Beneficiaries.Primary[2].Bps = 3333
					},
					wantPtr: "/payload/beneficiaries/primary",
				},
				{
					name: "primary_10001",
					mutate: func(e *planning.OwnershipEdge) {
						e.AssetRef = "policy:bad-p-10001"
						e.Beneficiaries.Primary[2].Bps = 3335
					},
					wantPtr: "/payload/beneficiaries/primary",
				},
				{
					name: "contingent_9999",
					mutate: func(e *planning.OwnershipEdge) {
						e.AssetRef = "policy:bad-c-9999"
						e.Beneficiaries.Contingent = []planning.OwnershipShare{
							{EntityRef: "entity:jo", Bps: 3333},
							{EntityRef: "entity:kit", Bps: 3333},
							{EntityRef: "entity:ren", Bps: 3333},
						}
					},
					wantPtr: "/payload/beneficiaries/contingent",
				},
				{
					name: "contingent_10001",
					mutate: func(e *planning.OwnershipEdge) {
						e.AssetRef = "policy:bad-c-10001"
						e.Beneficiaries.Contingent = []planning.OwnershipShare{
							{EntityRef: "entity:jo", Bps: 3333},
							{EntityRef: "entity:kit", Bps: 3333},
							{EntityRef: "entity:ren", Bps: 3335},
						}
					},
					wantPtr: "/payload/beneficiaries/contingent",
				},
				{
					name: "owners_9999",
					mutate: func(e *planning.OwnershipEdge) {
						e.AssetRef = "policy:bad-o-9999"
						e.CurrentTitling = planning.OwnershipTitle{Kind: planning.OwnershipTitleJoint, HolderRefs: []planning.AssetRef{"entity:alex", "entity:ren", "entity:jo"}}
						e.TargetTitling = e.CurrentTitling
						e.Owners = []planning.OwnershipShare{
							{EntityRef: "entity:alex", Bps: 3333},
							{EntityRef: "entity:ren", Bps: 3333},
							{EntityRef: "entity:jo", Bps: 3333},
						}
					},
					wantPtr: "/payload/owners",
				},
				{
					name: "owners_10001",
					mutate: func(e *planning.OwnershipEdge) {
						e.AssetRef = "policy:bad-o-10001"
						e.CurrentTitling = planning.OwnershipTitle{Kind: planning.OwnershipTitleJoint, HolderRefs: []planning.AssetRef{"entity:alex", "entity:ren", "entity:jo"}}
						e.TargetTitling = e.CurrentTitling
						e.Owners = []planning.OwnershipShare{
							{EntityRef: "entity:alex", Bps: 3333},
							{EntityRef: "entity:ren", Bps: 3333},
							{EntityRef: "entity:jo", Bps: 3335},
						}
					},
					wantPtr: "/payload/owners",
				},
				{
					name: "joined_tiers_5000_each_rejected",
					mutate: func(e *planning.OwnershipEdge) {
						e.AssetRef = "policy:bad-joined"
						e.Beneficiaries.Primary = []planning.OwnershipShare{{EntityRef: "entity:ren", Bps: 5000}}
						e.Beneficiaries.Contingent = []planning.OwnershipShare{{EntityRef: "entity:jo", Bps: 5000}}
					},
					wantPtr: "/payload/beneficiaries/primary",
				},
			}
			for _, tc := range saveCases {
				edge := baseline
				edge.Owners = slices.Clone(baseline.Owners)
				edge.Beneficiaries.Primary = slices.Clone(baseline.Beneficiaries.Primary)
				edge.Beneficiaries.Contingent = slices.Clone(baseline.Beneficiaries.Contingent)
				tc.mutate(&edge)
				_, err := h.SaveOwnershipEdge(ctx, planning.SaveOwnershipEdgeRequest{
					EffectiveAt: "2026-06-01",
					Payload:     edge,
				})
				assertOwnershipInvalidPointer(t, err, tc.wantPtr)
			}

			// Corrupt persisted shares injected directly into storage must fail AuditHouseholdOwnership
			// closed with a record location (not ErrInvalidInput).
			corruptCases := []struct {
				name       string
				key        string
				payload    string
				wantSubstr []string
			}{
				{
					name:       "corrupt_primary_9999",
					key:        "policy:corrupt-p-9999",
					payload:    `{"assetRef":"policy:corrupt-p-9999","currentTitling":{"kind":"individual","holderRefs":["entity:alex"]},"targetTitling":{"kind":"individual","holderRefs":["entity:alex"]},"fundingStatus":"intentionally_outside","owners":[{"entityRef":"entity:alex","bps":10000}],"beneficiaries":{"applicability":"designated","primary":[{"entityRef":"entity:ren","bps":3333},{"entityRef":"entity:kit","bps":3333},{"entityRef":"entity:elm","bps":3333}],"contingent":[{"entityRef":"entity:jo","bps":10000}]},"verifiedAsOf":"2026-06-01"}`,
					wantSubstr: []string{"ownership_edge", "policy:corrupt-p-9999", "/beneficiaries/primary", "9999"},
				},
				{
					name:       "corrupt_primary_10001",
					key:        "policy:corrupt-p-10001",
					payload:    `{"assetRef":"policy:corrupt-p-10001","currentTitling":{"kind":"individual","holderRefs":["entity:alex"]},"targetTitling":{"kind":"individual","holderRefs":["entity:alex"]},"fundingStatus":"intentionally_outside","owners":[{"entityRef":"entity:alex","bps":10000}],"beneficiaries":{"applicability":"designated","primary":[{"entityRef":"entity:ren","bps":3333},{"entityRef":"entity:kit","bps":3333},{"entityRef":"entity:elm","bps":3335}],"contingent":[{"entityRef":"entity:jo","bps":10000}]},"verifiedAsOf":"2026-06-01"}`,
					wantSubstr: []string{"ownership_edge", "policy:corrupt-p-10001", "/beneficiaries/primary", "10001"},
				},
				{
					name:       "corrupt_contingent_9999",
					key:        "policy:corrupt-c-9999",
					payload:    `{"assetRef":"policy:corrupt-c-9999","currentTitling":{"kind":"individual","holderRefs":["entity:alex"]},"targetTitling":{"kind":"individual","holderRefs":["entity:alex"]},"fundingStatus":"intentionally_outside","owners":[{"entityRef":"entity:alex","bps":10000}],"beneficiaries":{"applicability":"designated","primary":[{"entityRef":"entity:ren","bps":10000}],"contingent":[{"entityRef":"entity:jo","bps":9999}]},"verifiedAsOf":"2026-06-01"}`,
					wantSubstr: []string{"ownership_edge", "policy:corrupt-c-9999", "/beneficiaries/contingent", "9999"},
				},
				{
					name:       "corrupt_owners_10001",
					key:        "policy:corrupt-o-10001",
					payload:    `{"assetRef":"policy:corrupt-o-10001","currentTitling":{"kind":"joint","holderRefs":["entity:alex","entity:ren"]},"targetTitling":{"kind":"joint","holderRefs":["entity:alex","entity:ren"]},"fundingStatus":"intentionally_outside","owners":[{"entityRef":"entity:alex","bps":5001},{"entityRef":"entity:ren","bps":5000}],"beneficiaries":{"applicability":"not_applicable"},"transferEvidence":"survivorship","verifiedAsOf":"2026-06-01"}`,
					wantSubstr: []string{"ownership_edge", "policy:corrupt-o-10001", "/owners", "10001"},
				},
				{
					name:       "corrupt_fractional_bps",
					key:        "policy:corrupt-frac",
					payload:    `{"assetRef":"policy:corrupt-frac","currentTitling":{"kind":"individual","holderRefs":["entity:alex"]},"targetTitling":{"kind":"individual","holderRefs":["entity:alex"]},"fundingStatus":"intentionally_outside","owners":[{"entityRef":"entity:alex","bps":10000}],"beneficiaries":{"applicability":"designated","primary":[{"entityRef":"entity:ren","bps":3333.5},{"entityRef":"entity:kit","bps":6666.5}]},"verifiedAsOf":"2026-06-01"}`,
					wantSubstr: []string{"ownership_edge", "policy:corrupt-frac"},
				},
			}

			for _, tc := range corruptCases {
				t.Run(tc.name, func(t *testing.T) {
					rowBytes := makeRawOwnershipEnvelopeRow(t, 1, 1, tc.payload)
					if err := st.Update(ctx, func(w household.Writer) error {
						return w.Put(storage.K("ownershipedge", tc.key), rowBytes)
					}); err != nil {
						t.Fatalf("inject corrupt row: %v", err)
					}
					t.Cleanup(func() {
						_ = st.Update(ctx, func(w household.Writer) error {
							return w.Delete(storage.K("ownershipedge", tc.key))
						})
					})

					_, err := h.AuditHouseholdOwnership(ctx, planning.OwnershipAuditRequest{})
					if err == nil {
						t.Fatalf("AuditHouseholdOwnership(%s) succeeded, want fail-closed error", tc.name)
					}
					if errors.Is(err, planning.ErrInvalidInput) {
						t.Fatalf("AuditHouseholdOwnership(%s) returned ErrInvalidInput (%v); stored corruption must not be classified as caller input error", tc.name, err)
					}
					for _, sub := range tc.wantSubstr {
						if !strings.Contains(err.Error(), sub) {
							t.Fatalf("err %q missing expected location/detail %q", err.Error(), sub)
						}
					}
				})
			}
		})
	}
}

func TestAuditHouseholdOwnershipAC2RetirementAndHSAAccounts(t *testing.T) {
	ctx := context.Background()
	retirementKinds := []string{"401k", "traditional-ira", "roth-ira", "hsa"}
	valuationCases := []struct {
		name    string
		balance planning.Balance
	}{
		{name: "known_zero", balance: planning.KnownBalance(planning.USDFromCents(0))},
		{name: "unknown_balance", balance: planning.Balance{}},
		{name: "non_round_10_07", balance: planning.KnownBalance(planning.USDFromCents(1007))},
	}

	for _, backend := range ownershipTestBackends() {
		t.Run(backend.name, func(t *testing.T) {
			for _, kind := range retirementKinds {
				t.Run(kind, func(t *testing.T) {
					var firstBaselineJSON []byte
					var firstNoContingentJSON []byte
					var firstNoPrimaryJSON []byte
					var firstTrustTargetJSON []byte

					for _, val := range valuationCases {
						t.Run(val.name, func(t *testing.T) {
							h, st := backend.open(t)
							seedAuditBaseEntities(t, ctx, h)
							acctID := "acct-" + kind
							acctRef := planning.AssetRef("account:" + acctID)
							saveAuditAccount(t, ctx, h, acctID, kind, val.balance)

							indivTitle := planning.OwnershipTitle{
								Kind:       planning.OwnershipTitleIndividual,
								HolderRefs: []planning.AssetRef{"entity:alex"},
							}
							trustTitle := planning.OwnershipTitle{
								Kind:       planning.OwnershipTitleTrust,
								HolderRefs: []planning.AssetRef{"entity:elm"},
							}
							soleOwner := []planning.OwnershipShare{{EntityRef: "entity:alex", Bps: 10000}}

							// 1. Complete verified baseline -> individual_designation_recorded + complete:true.
							rev1, err := h.SaveOwnershipEdge(ctx, planning.SaveOwnershipEdgeRequest{
								EffectiveAt: "2026-06-01",
								Payload: planning.OwnershipEdge{
									AssetRef:       acctRef,
									CurrentTitling: indivTitle,
									TargetTitling:  indivTitle,
									FundingStatus:  planning.OwnershipFundingIntentionallyOutside,
									Owners:         soleOwner,
									Beneficiaries: planning.BeneficiaryDesignations{
										Applicability: planning.BeneficiaryApplicabilityDesignated,
										Primary:       []planning.OwnershipShare{{EntityRef: "entity:ren", Bps: 10000}},
										Contingent:    []planning.OwnershipShare{{EntityRef: "entity:kit", Bps: 10000}},
									},
									TransferEvidence: planning.TransferEvidenceNone,
									VerifiedAsOf:     "2026-06-01",
								},
							})
							if err != nil {
								t.Fatalf("SaveOwnershipEdge(baseline): %v", err)
							}
							baseAudit, err := h.AuditHouseholdOwnership(ctx, planning.OwnershipAuditRequest{})
							if err != nil {
								t.Fatalf("AuditHouseholdOwnership(baseline): %v", err)
							}
							wantBase := planning.OwnershipAuditResult{
								Complete:       true,
								AssetsReviewed: 1,
								Findings: []planning.OwnershipAuditFinding{
									{Ref: acctRef, Code: planning.OwnershipFindingIndividualRecorded, Path: "/beneficiaries"},
								},
							}
							if !reflect.DeepEqual(baseAudit, wantBase) {
								t.Fatalf("baseline audit = %+v, want %+v", baseAudit, wantBase)
							}
							baseJSON, _ := json.Marshal(baseAudit)
							if firstBaselineJSON == nil {
								firstBaselineJSON = baseJSON
							} else if !bytes.Equal(firstBaselineJSON, baseJSON) {
								t.Fatalf("baseline differed across valuations: got %s, want %s", baseJSON, firstBaselineJSON)
							}

							// 2. Remove contingent -> missing_contingent + complete:false (no confirmation).
							rev2, err := h.SaveOwnershipEdge(ctx, planning.SaveOwnershipEdgeRequest{
								EffectiveAt:      "2026-06-02",
								ExpectedRevision: rev1.Revision,
								Payload: planning.OwnershipEdge{
									AssetRef:       acctRef,
									CurrentTitling: indivTitle,
									TargetTitling:  indivTitle,
									FundingStatus:  planning.OwnershipFundingIntentionallyOutside,
									Owners:         soleOwner,
									Beneficiaries: planning.BeneficiaryDesignations{
										Applicability: planning.BeneficiaryApplicabilityDesignated,
										Primary:       []planning.OwnershipShare{{EntityRef: "entity:ren", Bps: 10000}},
									},
									TransferEvidence: planning.TransferEvidenceNone,
									VerifiedAsOf:     "2026-06-02",
								},
							})
							if err != nil {
								t.Fatalf("SaveOwnershipEdge(no-contingent): %v", err)
							}
							noContAudit, err := h.AuditHouseholdOwnership(ctx, planning.OwnershipAuditRequest{})
							if err != nil {
								t.Fatalf("AuditHouseholdOwnership(no-contingent): %v", err)
							}
							wantNoCont := planning.OwnershipAuditResult{
								Complete:       false,
								AssetsReviewed: 1,
								Findings: []planning.OwnershipAuditFinding{
									{Ref: acctRef, Code: planning.OwnershipFindingMissingContingent, Path: "/beneficiaries/contingent"},
								},
							}
							if !reflect.DeepEqual(noContAudit, wantNoCont) {
								t.Fatalf("no-contingent audit = %+v, want %+v", noContAudit, wantNoCont)
							}
							noContJSON, _ := json.Marshal(noContAudit)
							if firstNoContingentJSON == nil {
								firstNoContingentJSON = noContJSON
							} else if !bytes.Equal(firstNoContingentJSON, noContJSON) {
								t.Fatalf("no-contingent differed across valuations: got %s, want %s", noContJSON, firstNoContingentJSON)
							}

							// 3. Remove primary -> missing_primary + complete:false (no confirmation).
							rev3, err := h.SaveOwnershipEdge(ctx, planning.SaveOwnershipEdgeRequest{
								EffectiveAt:      "2026-06-03",
								ExpectedRevision: rev2.Revision,
								Payload: planning.OwnershipEdge{
									AssetRef:       acctRef,
									CurrentTitling: indivTitle,
									TargetTitling:  indivTitle,
									FundingStatus:  planning.OwnershipFundingIntentionallyOutside,
									Owners:         soleOwner,
									Beneficiaries: planning.BeneficiaryDesignations{
										Applicability: planning.BeneficiaryApplicabilityDesignated,
										Contingent:    []planning.OwnershipShare{{EntityRef: "entity:kit", Bps: 10000}},
									},
									TransferEvidence: planning.TransferEvidenceNone,
									VerifiedAsOf:     "2026-06-03",
								},
							})
							if err != nil {
								t.Fatalf("SaveOwnershipEdge(no-primary): %v", err)
							}
							noPrimAudit, err := h.AuditHouseholdOwnership(ctx, planning.OwnershipAuditRequest{})
							if err != nil {
								t.Fatalf("AuditHouseholdOwnership(no-primary): %v", err)
							}
							wantNoPrim := planning.OwnershipAuditResult{
								Complete:       false,
								AssetsReviewed: 1,
								Findings: []planning.OwnershipAuditFinding{
									{Ref: acctRef, Code: planning.OwnershipFindingMissingPrimary, Path: "/beneficiaries/primary"},
									{Ref: acctRef, Code: planning.OwnershipFindingPotentialProbate, Path: "/transferEvidence"},
								},
							}
							if !reflect.DeepEqual(noPrimAudit, wantNoPrim) {
								t.Fatalf("no-primary audit = %+v, want %+v", noPrimAudit, wantNoPrim)
							}
							noPrimJSON, _ := json.Marshal(noPrimAudit)
							if firstNoPrimaryJSON == nil {
								firstNoPrimaryJSON = noPrimJSON
							} else if !bytes.Equal(firstNoPrimaryJSON, noPrimJSON) {
								t.Fatalf("no-primary differed across valuations: got %s, want %s", noPrimJSON, firstNoPrimaryJSON)
							}

							// 4. Unverified title (verifiedAsOf omitted) -> unverified_title + complete:false (no confirmation).
							rev4, err := h.SaveOwnershipEdge(ctx, planning.SaveOwnershipEdgeRequest{
								EffectiveAt:      "2026-06-04",
								ExpectedRevision: rev3.Revision,
								Payload: planning.OwnershipEdge{
									AssetRef:       acctRef,
									CurrentTitling: indivTitle,
									TargetTitling:  indivTitle,
									FundingStatus:  planning.OwnershipFundingIntentionallyOutside,
									Owners:         soleOwner,
									Beneficiaries: planning.BeneficiaryDesignations{
										Applicability: planning.BeneficiaryApplicabilityDesignated,
										Primary:       []planning.OwnershipShare{{EntityRef: "entity:ren", Bps: 10000}},
										Contingent:    []planning.OwnershipShare{{EntityRef: "entity:kit", Bps: 10000}},
									},
									TransferEvidence: planning.TransferEvidenceNone,
								},
							})
							if err != nil {
								t.Fatalf("SaveOwnershipEdge(unverified): %v", err)
							}
							unverAudit, err := h.AuditHouseholdOwnership(ctx, planning.OwnershipAuditRequest{})
							if err != nil {
								t.Fatalf("AuditHouseholdOwnership(unverified): %v", err)
							}
							wantUnver := planning.OwnershipAuditResult{
								Complete:       false,
								AssetsReviewed: 1,
								Findings: []planning.OwnershipAuditFinding{
									{Ref: acctRef, Code: planning.OwnershipFindingUnverifiedTitle, Path: "/verifiedAsOf"},
								},
							}
							if !reflect.DeepEqual(unverAudit, wantUnver) {
								t.Fatalf("unverified audit = %+v, want %+v", unverAudit, wantUnver)
							}

							// 5. Beneficiaries marked not_applicable on retirement/HSA -> designation_unverified + complete:false.
							rev5, err := h.SaveOwnershipEdge(ctx, planning.SaveOwnershipEdgeRequest{
								EffectiveAt:      "2026-06-05",
								ExpectedRevision: rev4.Revision,
								Payload: planning.OwnershipEdge{
									AssetRef:       acctRef,
									CurrentTitling: indivTitle,
									TargetTitling:  indivTitle,
									FundingStatus:  planning.OwnershipFundingIntentionallyOutside,
									Owners:         soleOwner,
									Beneficiaries: planning.BeneficiaryDesignations{
										Applicability: planning.BeneficiaryApplicabilityNotApplicable,
									},
									TransferEvidence: planning.TransferEvidencePODTOD,
									VerifiedAsOf:     "2026-06-05",
								},
							})
							if err != nil {
								t.Fatalf("SaveOwnershipEdge(not-applicable): %v", err)
							}
							notAppAudit, err := h.AuditHouseholdOwnership(ctx, planning.OwnershipAuditRequest{})
							if err != nil {
								t.Fatalf("AuditHouseholdOwnership(not-applicable): %v", err)
							}
							wantNotApp := planning.OwnershipAuditResult{
								Complete:       false,
								AssetsReviewed: 1,
								Findings: []planning.OwnershipAuditFinding{
									{Ref: acctRef, Code: planning.OwnershipFindingDesignationUnverified, Path: "/beneficiaries/applicability"},
								},
							}
							if !reflect.DeepEqual(notAppAudit, wantNotApp) {
								t.Fatalf("not-applicable audit = %+v, want %+v", notAppAudit, wantNotApp)
							}

							// 6. Trust-title target -> review_account_titling, suppressing pending_trust_retitling and confirmation.
							rev6, err := h.SaveOwnershipEdge(ctx, planning.SaveOwnershipEdgeRequest{
								EffectiveAt:      "2026-06-06",
								ExpectedRevision: rev5.Revision,
								Payload: planning.OwnershipEdge{
									AssetRef:       acctRef,
									CurrentTitling: indivTitle,
									TargetTitling:  trustTitle,
									FundingStatus:  planning.OwnershipFundingPending,
									Owners:         soleOwner,
									Beneficiaries: planning.BeneficiaryDesignations{
										Applicability: planning.BeneficiaryApplicabilityDesignated,
										Primary:       []planning.OwnershipShare{{EntityRef: "entity:ren", Bps: 10000}},
										Contingent:    []planning.OwnershipShare{{EntityRef: "entity:kit", Bps: 10000}},
									},
									TransferEvidence: planning.TransferEvidenceNone,
									VerifiedAsOf:     "2026-06-06",
								},
							})
							if err != nil {
								t.Fatalf("SaveOwnershipEdge(trust-target): %v", err)
							}
							trustTargetAudit, err := h.AuditHouseholdOwnership(ctx, planning.OwnershipAuditRequest{})
							if err != nil {
								t.Fatalf("AuditHouseholdOwnership(trust-target): %v", err)
							}
							wantTrustTarget := planning.OwnershipAuditResult{
								Complete:       true,
								AssetsReviewed: 1,
								Findings: []planning.OwnershipAuditFinding{
									{Ref: acctRef, Code: planning.OwnershipFindingReviewAccountTitling, Path: "/targetTitling"},
								},
							}
							if !reflect.DeepEqual(trustTargetAudit, wantTrustTarget) {
								t.Fatalf("trust-target audit = %+v, want %+v", trustTargetAudit, wantTrustTarget)
							}
							trustTargetJSON, _ := json.Marshal(trustTargetAudit)
							if firstTrustTargetJSON == nil {
								firstTrustTargetJSON = trustTargetJSON
							} else if !bytes.Equal(firstTrustTargetJSON, trustTargetJSON) {
								t.Fatalf("trust-target differed across valuations: got %s, want %s", trustTargetJSON, firstTrustTargetJSON)
							}

							// 7. Funded trust title on retirement/HSA also emits review_account_titling (never confirmation).
							if _, err := h.SaveOwnershipEdge(ctx, planning.SaveOwnershipEdgeRequest{
								EffectiveAt:      "2026-06-07",
								ExpectedRevision: rev6.Revision,
								Payload: planning.OwnershipEdge{
									AssetRef:       acctRef,
									CurrentTitling: trustTitle,
									TargetTitling:  trustTitle,
									FundingStatus:  planning.OwnershipFundingFunded,
									Owners:         []planning.OwnershipShare{{EntityRef: "entity:elm", Bps: 10000}},
									Beneficiaries: planning.BeneficiaryDesignations{
										Applicability: planning.BeneficiaryApplicabilityDesignated,
										Primary:       []planning.OwnershipShare{{EntityRef: "entity:ren", Bps: 10000}},
										Contingent:    []planning.OwnershipShare{{EntityRef: "entity:kit", Bps: 10000}},
									},
									TransferEvidence: planning.TransferEvidenceNone,
									VerifiedAsOf:     "2026-06-07",
								},
							}); err != nil {
								t.Fatalf("SaveOwnershipEdge(funded-trust): %v", err)
							}
							fundedAudit, err := h.AuditHouseholdOwnership(ctx, planning.OwnershipAuditRequest{})
							if err != nil {
								t.Fatalf("AuditHouseholdOwnership(funded-trust): %v", err)
							}
							if !reflect.DeepEqual(fundedAudit, wantTrustTarget) {
								t.Fatalf("funded-trust audit = %+v, want %+v", fundedAudit, wantTrustTarget)
							}

							// 8. Verify non-round $10.07 valuation was preserved untouched.
							acctAfter, err := h.InvestmentAccount(ctx, acctID)
							if err != nil {
								t.Fatalf("InvestmentAccount(%s): %v", acctID, err)
							}
							gotVal, gotKnown := acctAfter.Account.Balance.Value()
							wantVal, wantKnown := val.balance.Value()
							if gotKnown != wantKnown || gotVal != wantVal {
								t.Fatalf("balance after audit = (%v, %v), want (%v, %v)", gotVal, gotKnown, wantVal, wantKnown)
							}
							assertStoreClean(t, ctx, st)
						})
					}
				})
			}

			// Non-retirement brokerage account with identical individual setup must NOT emit
			// individual_designation_recorded and MUST emit pending_trust_retitling on trust target.
			t.Run("brokerage_not_retirement", func(t *testing.T) {
				h, _ := backend.open(t)
				seedAuditBaseEntities(t, ctx, h)
				saveAuditAccount(t, ctx, h, "broker-1", "brokerage", planning.KnownBalance(planning.USDFromCents(1007)))
				indivTitle := planning.OwnershipTitle{Kind: planning.OwnershipTitleIndividual, HolderRefs: []planning.AssetRef{"entity:alex"}}
				rev1, err := h.SaveOwnershipEdge(ctx, planning.SaveOwnershipEdgeRequest{
					EffectiveAt: "2026-06-01",
					Payload: planning.OwnershipEdge{
						AssetRef:       "account:broker-1",
						CurrentTitling: indivTitle,
						TargetTitling:  indivTitle,
						FundingStatus:  planning.OwnershipFundingIntentionallyOutside,
						Owners:         []planning.OwnershipShare{{EntityRef: "entity:alex", Bps: 10000}},
						Beneficiaries: planning.BeneficiaryDesignations{
							Applicability: planning.BeneficiaryApplicabilityDesignated,
							Primary:       []planning.OwnershipShare{{EntityRef: "entity:ren", Bps: 10000}},
							Contingent:    []planning.OwnershipShare{{EntityRef: "entity:kit", Bps: 10000}},
						},
						VerifiedAsOf: "2026-06-01",
					},
				})
				if err != nil {
					t.Fatalf("SaveOwnershipEdge(broker-1): %v", err)
				}
				res, err := h.AuditHouseholdOwnership(ctx, planning.OwnershipAuditRequest{})
				if err != nil {
					t.Fatalf("AuditHouseholdOwnership(broker-1): %v", err)
				}
				if !res.Complete || res.AssetsReviewed != 1 || len(res.Findings) != 0 {
					t.Fatalf("brokerage audit = %+v, want complete with 0 findings", res)
				}
				// Pending trust target emits pending_trust_retitling (not review_account_titling).
				if _, err := h.SaveOwnershipEdge(ctx, planning.SaveOwnershipEdgeRequest{
					EffectiveAt:      "2026-06-02",
					ExpectedRevision: rev1.Revision,
					Payload: planning.OwnershipEdge{
						AssetRef:       "account:broker-1",
						CurrentTitling: indivTitle,
						TargetTitling:  planning.OwnershipTitle{Kind: planning.OwnershipTitleTrust, HolderRefs: []planning.AssetRef{"entity:elm"}},
						FundingStatus:  planning.OwnershipFundingPending,
						Owners:         []planning.OwnershipShare{{EntityRef: "entity:alex", Bps: 10000}},
						Beneficiaries: planning.BeneficiaryDesignations{
							Applicability: planning.BeneficiaryApplicabilityNotApplicable,
						},
						TransferEvidence: planning.TransferEvidencePODTOD,
						VerifiedAsOf:     "2026-06-02",
					},
				}); err != nil {
					t.Fatalf("SaveOwnershipEdge(broker-1 pending): %v", err)
				}
				res, err = h.AuditHouseholdOwnership(ctx, planning.OwnershipAuditRequest{})
				if err != nil {
					t.Fatalf("AuditHouseholdOwnership(broker-1 pending): %v", err)
				}
				want := []planning.OwnershipAuditFinding{
					{Ref: "account:broker-1", Code: planning.OwnershipFindingPendingTrustRetitling, Path: "/currentTitling"},
				}
				if !res.Complete || !reflect.DeepEqual(res.Findings, want) {
					t.Fatalf("brokerage pending audit = %+v, want complete with %+v", res, want)
				}
			})
		})
	}
}

func TestAuditHouseholdOwnershipAC2ProbateScreeningAndEvidenceGaps(t *testing.T) {
	ctx := context.Background()

	indivTitle := planning.OwnershipTitle{Kind: planning.OwnershipTitleIndividual, HolderRefs: []planning.AssetRef{"entity:alex"}}
	jointTitle := planning.OwnershipTitle{Kind: planning.OwnershipTitleJoint, HolderRefs: []planning.AssetRef{"entity:alex", "entity:ren"}}
	trustTitle := planning.OwnershipTitle{Kind: planning.OwnershipTitleTrust, HolderRefs: []planning.AssetRef{"entity:elm"}}
	soleOwner := []planning.OwnershipShare{{EntityRef: "entity:alex", Bps: 10000}}
	jointOwners := []planning.OwnershipShare{{EntityRef: "entity:alex", Bps: 5000}, {EntityRef: "entity:ren", Bps: 5000}}
	trustOwner := []planning.OwnershipShare{{EntityRef: "entity:elm", Bps: 10000}}

	cases := []struct {
		name         string
		edge         planning.OwnershipEdge
		wantComplete bool
		wantFindings []planning.OwnershipAuditFinding
	}{
		{
			name: "sole_non_trust_none_no_beneficiary_triggers_probate_review",
			edge: planning.OwnershipEdge{
				AssetRef:         "account:broker-1",
				CurrentTitling:   indivTitle,
				TargetTitling:    indivTitle,
				FundingStatus:    planning.OwnershipFundingIntentionallyOutside,
				Owners:           soleOwner,
				Beneficiaries:    planning.BeneficiaryDesignations{Applicability: planning.BeneficiaryApplicabilityNotApplicable},
				TransferEvidence: planning.TransferEvidenceNone,
				VerifiedAsOf:     "2026-06-01",
			},
			wantComplete: true,
			wantFindings: []planning.OwnershipAuditFinding{
				{Ref: "account:broker-1", Code: planning.OwnershipFindingPotentialProbate, Path: "/transferEvidence"},
			},
		},
		{
			name: "sole_non_trust_pod_tod_clears_probate_review",
			edge: planning.OwnershipEdge{
				AssetRef:         "account:broker-1",
				CurrentTitling:   indivTitle,
				TargetTitling:    indivTitle,
				FundingStatus:    planning.OwnershipFundingIntentionallyOutside,
				Owners:           soleOwner,
				Beneficiaries:    planning.BeneficiaryDesignations{Applicability: planning.BeneficiaryApplicabilityNotApplicable},
				TransferEvidence: planning.TransferEvidencePODTOD,
				VerifiedAsOf:     "2026-06-01",
			},
			wantComplete: true,
			wantFindings: []planning.OwnershipAuditFinding{},
		},
		{
			name: "joint_non_trust_none_triggers_probate_review_never_assumes_survivorship",
			edge: planning.OwnershipEdge{
				AssetRef:         "account:broker-1",
				CurrentTitling:   jointTitle,
				TargetTitling:    jointTitle,
				FundingStatus:    planning.OwnershipFundingIntentionallyOutside,
				Owners:           jointOwners,
				Beneficiaries:    planning.BeneficiaryDesignations{Applicability: planning.BeneficiaryApplicabilityNotApplicable},
				TransferEvidence: planning.TransferEvidenceNone,
				VerifiedAsOf:     "2026-06-01",
			},
			wantComplete: true,
			wantFindings: []planning.OwnershipAuditFinding{
				{Ref: "account:broker-1", Code: planning.OwnershipFindingPotentialProbate, Path: "/transferEvidence"},
			},
		},
		{
			name: "joint_non_trust_documented_survivorship_clears_probate_review",
			edge: planning.OwnershipEdge{
				AssetRef:         "account:broker-1",
				CurrentTitling:   jointTitle,
				TargetTitling:    jointTitle,
				FundingStatus:    planning.OwnershipFundingIntentionallyOutside,
				Owners:           jointOwners,
				Beneficiaries:    planning.BeneficiaryDesignations{Applicability: planning.BeneficiaryApplicabilityNotApplicable},
				TransferEvidence: planning.TransferEvidenceSurvivorship,
				VerifiedAsOf:     "2026-06-01",
			},
			wantComplete: true,
			wantFindings: []planning.OwnershipAuditFinding{},
		},
		{
			name: "joint_non_trust_unknown_evidence_flags_transfer_evidence_unknown_incomplete",
			edge: planning.OwnershipEdge{
				AssetRef:         "account:broker-1",
				CurrentTitling:   jointTitle,
				TargetTitling:    jointTitle,
				FundingStatus:    planning.OwnershipFundingIntentionallyOutside,
				Owners:           jointOwners,
				Beneficiaries:    planning.BeneficiaryDesignations{Applicability: planning.BeneficiaryApplicabilityNotApplicable},
				TransferEvidence: planning.TransferEvidenceUnknown,
				VerifiedAsOf:     "2026-06-01",
			},
			wantComplete: false,
			wantFindings: []planning.OwnershipAuditFinding{
				{Ref: "account:broker-1", Code: planning.OwnershipFindingTransferUnknown, Path: "/transferEvidence"},
			},
		},
		{
			name: "sole_non_trust_omitted_evidence_flags_transfer_evidence_unknown_incomplete",
			edge: planning.OwnershipEdge{
				AssetRef:       "account:broker-1",
				CurrentTitling: indivTitle,
				TargetTitling:  indivTitle,
				FundingStatus:  planning.OwnershipFundingIntentionallyOutside,
				Owners:         soleOwner,
				Beneficiaries:  planning.BeneficiaryDesignations{Applicability: planning.BeneficiaryApplicabilityNotApplicable},
				VerifiedAsOf:   "2026-06-01",
			},
			wantComplete: false,
			wantFindings: []planning.OwnershipAuditFinding{
				{Ref: "account:broker-1", Code: planning.OwnershipFindingTransferUnknown, Path: "/transferEvidence"},
			},
		},
		{
			name: "sole_estate_primary_beneficiary_still_triggers_probate_review",
			edge: planning.OwnershipEdge{
				AssetRef:       "account:broker-1",
				CurrentTitling: indivTitle,
				TargetTitling:  indivTitle,
				FundingStatus:  planning.OwnershipFundingIntentionallyOutside,
				Owners:         soleOwner,
				Beneficiaries: planning.BeneficiaryDesignations{
					Applicability: planning.BeneficiaryApplicabilityDesignated,
					Primary:       []planning.OwnershipShare{{EntityRef: "entity:alex-estate", Bps: 10000}},
					Contingent:    []planning.OwnershipShare{{EntityRef: "entity:kit", Bps: 10000}},
				},
				TransferEvidence: planning.TransferEvidenceNone,
				VerifiedAsOf:     "2026-06-01",
			},
			wantComplete: true,
			wantFindings: []planning.OwnershipAuditFinding{
				{Ref: "account:broker-1", Code: planning.OwnershipFindingPotentialProbate, Path: "/transferEvidence"},
			},
		},
		{
			name: "non_estate_primary_beneficiary_clears_probate_and_unknown_evidence",
			edge: planning.OwnershipEdge{
				AssetRef:       "account:broker-1",
				CurrentTitling: indivTitle,
				TargetTitling:  indivTitle,
				FundingStatus:  planning.OwnershipFundingIntentionallyOutside,
				Owners:         soleOwner,
				Beneficiaries: planning.BeneficiaryDesignations{
					Applicability: planning.BeneficiaryApplicabilityDesignated,
					Primary:       []planning.OwnershipShare{{EntityRef: "entity:ren", Bps: 10000}},
					Contingent:    []planning.OwnershipShare{{EntityRef: "entity:kit", Bps: 10000}},
				},
				TransferEvidence: planning.TransferEvidenceUnknown,
				VerifiedAsOf:     "2026-06-01",
			},
			wantComplete: true,
			wantFindings: []planning.OwnershipAuditFinding{},
		},
		{
			name: "unverified_title_with_none_emits_unverified_only_not_probate_review",
			edge: planning.OwnershipEdge{
				AssetRef:         "account:broker-1",
				CurrentTitling:   indivTitle,
				TargetTitling:    indivTitle,
				FundingStatus:    planning.OwnershipFundingIntentionallyOutside,
				Owners:           soleOwner,
				Beneficiaries:    planning.BeneficiaryDesignations{Applicability: planning.BeneficiaryApplicabilityNotApplicable},
				TransferEvidence: planning.TransferEvidenceNone,
			},
			wantComplete: false,
			wantFindings: []planning.OwnershipAuditFinding{
				{Ref: "account:broker-1", Code: planning.OwnershipFindingUnverifiedTitle, Path: "/verifiedAsOf"},
			},
		},
		{
			name: "omitted_beneficiary_applicability_emits_designation_unverified_incomplete",
			edge: planning.OwnershipEdge{
				AssetRef:         "account:broker-1",
				CurrentTitling:   indivTitle,
				TargetTitling:    indivTitle,
				FundingStatus:    planning.OwnershipFundingIntentionallyOutside,
				Owners:           soleOwner,
				TransferEvidence: planning.TransferEvidencePODTOD,
				VerifiedAsOf:     "2026-06-01",
			},
			wantComplete: false,
			wantFindings: []planning.OwnershipAuditFinding{
				{Ref: "account:broker-1", Code: planning.OwnershipFindingDesignationUnverified, Path: "/beneficiaries/applicability"},
			},
		},
		{
			name: "funded_trust_clears_probate_even_with_unknown_transfer_evidence",
			edge: planning.OwnershipEdge{
				AssetRef:         "account:broker-1",
				CurrentTitling:   trustTitle,
				TargetTitling:    trustTitle,
				FundingStatus:    planning.OwnershipFundingFunded,
				Owners:           trustOwner,
				Beneficiaries:    planning.BeneficiaryDesignations{Applicability: planning.BeneficiaryApplicabilityNotApplicable},
				TransferEvidence: planning.TransferEvidenceUnknown,
				VerifiedAsOf:     "2026-06-01",
			},
			wantComplete: true,
			wantFindings: []planning.OwnershipAuditFinding{},
		},
	}

	for _, backend := range ownershipTestBackends() {
		t.Run(backend.name, func(t *testing.T) {
			for _, tc := range cases {
				t.Run(tc.name, func(t *testing.T) {
					h, st := backend.open(t)
					seedAuditBaseEntities(t, ctx, h)
					saveAuditAccount(t, ctx, h, "broker-1", "brokerage", planning.KnownBalance(planning.USDFromCents(50000)))
					if _, err := h.SaveOwnershipEdge(ctx, planning.SaveOwnershipEdgeRequest{
						EffectiveAt: "2026-06-01",
						Payload:     tc.edge,
					}); err != nil {
						t.Fatalf("SaveOwnershipEdge: %v", err)
					}
					res, err := h.AuditHouseholdOwnership(ctx, planning.OwnershipAuditRequest{})
					if err != nil {
						t.Fatalf("AuditHouseholdOwnership: %v", err)
					}
					if res.Complete != tc.wantComplete || res.AssetsReviewed != 1 || !reflect.DeepEqual(res.Findings, tc.wantFindings) {
						t.Fatalf("audit = %+v, want {Complete:%v AssetsReviewed:1 Findings:%+v}", res, tc.wantComplete, tc.wantFindings)
					}
					assertStoreClean(t, ctx, st)
				})
			}
		})
	}
}

func TestAuditHouseholdOwnershipInsertionOrderInvariance(t *testing.T) {
	ctx := context.Background()

	seedScenario := func(t *testing.T, h *planning.Household, reverse bool) {
		t.Helper()
		entities := []planning.HouseholdEntity{
			{ID: "alex", Kind: planning.HouseholdEntityPerson, DisplayName: "Alex Rivera"},
			{ID: "ren", Kind: planning.HouseholdEntityPerson, DisplayName: "Ren Rivera"},
			{ID: "kit", Kind: planning.HouseholdEntityPerson, DisplayName: "Kit Rivera"},
			{ID: "jo", Kind: planning.HouseholdEntityPerson, DisplayName: "Jo Patel"},
			{ID: "elm", Kind: planning.HouseholdEntityTrust, DisplayName: "Elm Trust"},
			{ID: "alex-estate", Kind: planning.HouseholdEntityEstate, DisplayName: "Estate of Alex"},
		}
		if reverse {
			slices.Reverse(entities)
		}
		for _, ent := range entities {
			saveAuditEntity(t, ctx, h, ent.ID, ent.Kind, ent.DisplayName)
		}

		accounts := []struct {
			id, kind string
			bal      planning.Balance
		}{
			{"401k-alex", "401k", planning.KnownBalance(planning.USDFromCents(1007))},
			{"ira-alex", "traditional-ira", planning.KnownBalance(planning.USDFromCents(0))},
			{"A:B 1", "brokerage", planning.Balance{}},
			{"uncovered-acct", "roth-ira", planning.KnownBalance(planning.USDFromCents(0))},
		}
		if reverse {
			slices.Reverse(accounts)
		}
		for _, a := range accounts {
			saveAuditAccount(t, ctx, h, a.id, a.kind, a.bal)
		}

		props := []string{"home", "cabin"}
		if reverse {
			slices.Reverse(props)
		}
		for _, p := range props {
			saveAuditProperty(t, ctx, h, p)
		}

		grants := []string{"rsu-1", "rsu-2"}
		if reverse {
			slices.Reverse(grants)
		}
		for _, g := range grants {
			saveAuditGrant(t, ctx, h, g)
		}

		jointHolders := []planning.AssetRef{"entity:alex", "entity:ren"}
		jointOwners := []planning.OwnershipShare{{EntityRef: "entity:alex", Bps: 5000}, {EntityRef: "entity:ren", Bps: 5000}}
		splitPrimary := []planning.OwnershipShare{
			{EntityRef: "entity:ren", Bps: 3333},
			{EntityRef: "entity:kit", Bps: 3333},
			{EntityRef: "entity:elm", Bps: 3334},
		}
		if reverse {
			slices.Reverse(jointHolders)
			slices.Reverse(jointOwners)
			slices.Reverse(splitPrimary)
		}

		edges := []planning.OwnershipEdge{
			{
				AssetRef:       "account:401k-alex",
				CurrentTitling: planning.OwnershipTitle{Kind: planning.OwnershipTitleIndividual, HolderRefs: []planning.AssetRef{"entity:alex"}},
				TargetTitling:  planning.OwnershipTitle{Kind: planning.OwnershipTitleIndividual, HolderRefs: []planning.AssetRef{"entity:alex"}},
				FundingStatus:  planning.OwnershipFundingIntentionallyOutside,
				Owners:         []planning.OwnershipShare{{EntityRef: "entity:alex", Bps: 10000}},
				Beneficiaries: planning.BeneficiaryDesignations{
					Applicability: planning.BeneficiaryApplicabilityDesignated,
					Primary:       splitPrimary,
					Contingent:    []planning.OwnershipShare{{EntityRef: "entity:jo", Bps: 10000}},
				},
				VerifiedAsOf: "2026-06-01",
			},
			{
				AssetRef:       "account:ira-alex",
				CurrentTitling: planning.OwnershipTitle{Kind: planning.OwnershipTitleIndividual, HolderRefs: []planning.AssetRef{"entity:alex"}},
				TargetTitling:  planning.OwnershipTitle{Kind: planning.OwnershipTitleTrust, HolderRefs: []planning.AssetRef{"entity:elm"}},
				FundingStatus:  planning.OwnershipFundingPending,
				Owners:         []planning.OwnershipShare{{EntityRef: "entity:alex", Bps: 10000}},
				Beneficiaries: planning.BeneficiaryDesignations{
					Applicability: planning.BeneficiaryApplicabilityDesignated,
					Primary:       []planning.OwnershipShare{{EntityRef: "entity:ren", Bps: 10000}},
				},
				VerifiedAsOf: "2026-06-01",
			},
			{
				AssetRef:         "account:A%3AB%201",
				CurrentTitling:   planning.OwnershipTitle{Kind: planning.OwnershipTitleJoint, HolderRefs: jointHolders},
				TargetTitling:    planning.OwnershipTitle{Kind: planning.OwnershipTitleJoint, HolderRefs: jointHolders},
				FundingStatus:    planning.OwnershipFundingIntentionallyOutside,
				Owners:           jointOwners,
				Beneficiaries:    planning.BeneficiaryDesignations{Applicability: planning.BeneficiaryApplicabilityNotApplicable},
				TransferEvidence: planning.TransferEvidenceUnknown,
				VerifiedAsOf:     "2026-06-01",
			},
			{
				AssetRef:         "property:home",
				CurrentTitling:   planning.OwnershipTitle{Kind: planning.OwnershipTitleJoint, HolderRefs: jointHolders},
				TargetTitling:    planning.OwnershipTitle{Kind: planning.OwnershipTitleTrust, HolderRefs: []planning.AssetRef{"entity:elm"}},
				FundingStatus:    planning.OwnershipFundingPending,
				Owners:           jointOwners,
				Beneficiaries:    planning.BeneficiaryDesignations{Applicability: planning.BeneficiaryApplicabilityNotApplicable},
				TransferEvidence: planning.TransferEvidenceSurvivorship,
				VerifiedAsOf:     "2026-06-01",
			},
			{
				AssetRef:         "grant:rsu-1",
				CurrentTitling:   planning.OwnershipTitle{Kind: planning.OwnershipTitleIndividual, HolderRefs: []planning.AssetRef{"entity:alex"}},
				TargetTitling:    planning.OwnershipTitle{Kind: planning.OwnershipTitleIndividual, HolderRefs: []planning.AssetRef{"entity:alex"}},
				FundingStatus:    planning.OwnershipFundingIntentionallyOutside,
				Owners:           []planning.OwnershipShare{{EntityRef: "entity:alex", Bps: 10000}},
				Beneficiaries:    planning.BeneficiaryDesignations{Applicability: planning.BeneficiaryApplicabilityNotApplicable},
				TransferEvidence: planning.TransferEvidenceNone,
				VerifiedAsOf:     "2026-06-01",
			},
			{
				AssetRef:         "other:collectible",
				CurrentTitling:   planning.OwnershipTitle{Kind: planning.OwnershipTitleIndividual, HolderRefs: []planning.AssetRef{"entity:alex"}},
				TargetTitling:    planning.OwnershipTitle{Kind: planning.OwnershipTitleIndividual, HolderRefs: []planning.AssetRef{"entity:alex"}},
				FundingStatus:    planning.OwnershipFundingIntentionallyOutside,
				Owners:           []planning.OwnershipShare{{EntityRef: "entity:alex", Bps: 10000}},
				TransferEvidence: planning.TransferEvidenceNone,
			},
		}
		if reverse {
			slices.Reverse(edges)
		}
		for _, edge := range edges {
			if _, err := h.SaveOwnershipEdge(ctx, planning.SaveOwnershipEdgeRequest{
				EffectiveAt: "2026-06-01",
				Payload:     edge,
			}); err != nil {
				t.Fatalf("SaveOwnershipEdge(%s): %v", edge.AssetRef, err)
			}
		}
	}

	for _, backend := range ownershipTestBackends() {
		t.Run(backend.name, func(t *testing.T) {
			hFwd, _ := backend.open(t)
			hRev, _ := backend.open(t)

			seedScenario(t, hFwd, false)
			seedScenario(t, hRev, true)

			resFwd, err := hFwd.AuditHouseholdOwnership(ctx, planning.OwnershipAuditRequest{})
			if err != nil {
				t.Fatalf("AuditHouseholdOwnership(forward): %v", err)
			}
			resRev, err := hRev.AuditHouseholdOwnership(ctx, planning.OwnershipAuditRequest{})
			if err != nil {
				t.Fatalf("AuditHouseholdOwnership(reverse): %v", err)
			}

			rawFwd, err := json.Marshal(resFwd)
			if err != nil {
				t.Fatalf("Marshal forward: %v", err)
			}
			rawRev, err := json.Marshal(resRev)
			if err != nil {
				t.Fatalf("Marshal reverse: %v", err)
			}
			if !bytes.Equal(rawFwd, rawRev) {
				t.Fatalf("insertion-order mismatch:\nfwd=%s\nrev=%s", rawFwd, rawRev)
			}

			// Verify canonical ordering and validity of every emitted finding.
			if resFwd.AssetsReviewed != 9 || resFwd.Complete {
				t.Fatalf("AssetsReviewed=%d Complete=%v, want 9 and false", resFwd.AssetsReviewed, resFwd.Complete)
			}
			canonical := planning.CanonicalizeOwnershipAuditFindings(resFwd.Findings)
			if !reflect.DeepEqual(resFwd.Findings, canonical) {
				t.Fatalf("findings not canonically sorted/deduplicated:\ngot=%+v\nwant=%+v", resFwd.Findings, canonical)
			}
			for _, f := range resFwd.Findings {
				if err := f.Validate(); err != nil {
					t.Fatalf("invalid finding %+v: %v", f, err)
				}
			}
		})
	}
}

func TestAuditHouseholdOwnershipFailClosedCorruptionAndFutureVersions(t *testing.T) {
	ctx := context.Background()
	for _, backend := range ownershipTestBackends() {
		t.Run(backend.name, func(t *testing.T) {
			// 1. Dangling entity references in persisted ownership_edge and estate_instrument.
			danglingCases := []struct {
				name       string
				collection string
				key        string
				payload    string
				wantSubstr []string
			}{
				{
					name:       "edge_dangling_current_holder",
					collection: "ownershipedge",
					key:        "policy:dangling-holder",
					payload:    `{"assetRef":"policy:dangling-holder","currentTitling":{"kind":"individual","holderRefs":["entity:ghost"]},"targetTitling":{"kind":"individual","holderRefs":["entity:ghost"]},"fundingStatus":"intentionally_outside","owners":[{"entityRef":"entity:ghost","bps":10000}],"beneficiaries":{"applicability":"not_applicable"},"transferEvidence":"pod_tod","verifiedAsOf":"2026-06-01"}`,
					wantSubstr: []string{"ownership_edge", "policy:dangling-holder", "/currentTitling/holderRefs/0", "entity:ghost"},
				},
				{
					name:       "edge_dangling_custodian",
					collection: "ownershipedge",
					key:        "policy:dangling-cust",
					payload:    `{"assetRef":"policy:dangling-cust","currentTitling":{"kind":"utma","holderRefs":["entity:kit"],"custodianRef":"entity:ghost"},"targetTitling":{"kind":"utma","holderRefs":["entity:kit"],"custodianRef":"entity:ghost"},"fundingStatus":"intentionally_outside","owners":[{"entityRef":"entity:kit","bps":10000}],"beneficiaries":{"applicability":"not_applicable"},"transferEvidence":"none","verifiedAsOf":"2026-06-01"}`,
					wantSubstr: []string{"ownership_edge", "policy:dangling-cust", "/currentTitling/custodianRef", "entity:ghost"},
				},
				{
					name:       "edge_dangling_target_holder",
					collection: "ownershipedge",
					key:        "policy:dangling-target",
					payload:    `{"assetRef":"policy:dangling-target","currentTitling":{"kind":"individual","holderRefs":["entity:alex"]},"targetTitling":{"kind":"trust","holderRefs":["entity:ghost-trust"]},"fundingStatus":"pending","owners":[{"entityRef":"entity:alex","bps":10000}],"beneficiaries":{"applicability":"not_applicable"},"transferEvidence":"pod_tod","verifiedAsOf":"2026-06-01"}`,
					wantSubstr: []string{"ownership_edge", "policy:dangling-target", "/targetTitling/holderRefs/0", "entity:ghost-trust"},
				},
				{
					name:       "edge_dangling_primary_beneficiary",
					collection: "ownershipedge",
					key:        "policy:dangling-ben-p",
					payload:    `{"assetRef":"policy:dangling-ben-p","currentTitling":{"kind":"individual","holderRefs":["entity:alex"]},"targetTitling":{"kind":"individual","holderRefs":["entity:alex"]},"fundingStatus":"intentionally_outside","owners":[{"entityRef":"entity:alex","bps":10000}],"beneficiaries":{"applicability":"designated","primary":[{"entityRef":"entity:ghost","bps":10000}],"contingent":[{"entityRef":"entity:kit","bps":10000}]},"verifiedAsOf":"2026-06-01"}`,
					wantSubstr: []string{"ownership_edge", "policy:dangling-ben-p", "/beneficiaries/primary/0/entityRef", "entity:ghost"},
				},
				{
					name:       "edge_dangling_contingent_beneficiary",
					collection: "ownershipedge",
					key:        "policy:dangling-ben-c",
					payload:    `{"assetRef":"policy:dangling-ben-c","currentTitling":{"kind":"individual","holderRefs":["entity:alex"]},"targetTitling":{"kind":"individual","holderRefs":["entity:alex"]},"fundingStatus":"intentionally_outside","owners":[{"entityRef":"entity:alex","bps":10000}],"beneficiaries":{"applicability":"designated","primary":[{"entityRef":"entity:ren","bps":10000}],"contingent":[{"entityRef":"entity:ghost","bps":10000}]},"verifiedAsOf":"2026-06-01"}`,
					wantSubstr: []string{"ownership_edge", "policy:dangling-ben-c", "/beneficiaries/contingent/0/entityRef", "entity:ghost"},
				},
				{
					name:       "edge_wrong_entity_kind_person_as_trust",
					collection: "ownershipedge",
					key:        "policy:wrong-kind",
					payload:    `{"assetRef":"policy:wrong-kind","currentTitling":{"kind":"trust","holderRefs":["entity:alex"]},"targetTitling":{"kind":"trust","holderRefs":["entity:alex"]},"fundingStatus":"funded","owners":[{"entityRef":"entity:alex","bps":10000}],"beneficiaries":{"applicability":"not_applicable"},"verifiedAsOf":"2026-06-01"}`,
					wantSubstr: []string{"ownership_edge", "policy:wrong-kind", "/currentTitling/holderRefs/0", "trust"},
				},
				{
					name:       "instrument_dangling_subject",
					collection: "estateinstrument",
					key:        "bad-trust",
					payload:    `{"id":"bad-trust","kind":"revocable_trust","subjectRefs":["entity:ghost-trust"],"appointments":[]}`,
					wantSubstr: []string{"estate_instrument", "bad-trust", "/subjectRefs/0", "entity:ghost-trust"},
				},
				{
					name:       "instrument_dangling_appointment",
					collection: "estateinstrument",
					key:        "bad-will",
					payload:    `{"id":"bad-will","kind":"will","subjectRefs":["entity:alex"],"appointments":[{"role":"executor","entityRef":"entity:ghost","priority":1}]}`,
					wantSubstr: []string{"estate_instrument", "bad-will", "/appointments/0/entityRef", "entity:ghost"},
				},
				{
					name:       "instrument_dangling_ward",
					collection: "estateinstrument",
					key:        "bad-guardian",
					payload:    `{"id":"bad-guardian","kind":"will","subjectRefs":["entity:alex"],"appointments":[{"role":"guardian","entityRef":"entity:jo","priority":1,"wardRef":"entity:ghost-child"}]}`,
					wantSubstr: []string{"estate_instrument", "bad-guardian", "/appointments/0/wardRef", "entity:ghost-child"},
				},
				{
					name:       "edge_key_payload_mismatch",
					collection: "ownershipedge",
					key:        "policy:key-a",
					payload:    `{"assetRef":"policy:key-b","currentTitling":{"kind":"individual","holderRefs":["entity:alex"]},"targetTitling":{"kind":"individual","holderRefs":["entity:alex"]},"fundingStatus":"intentionally_outside","owners":[{"entityRef":"entity:alex","bps":10000}],"beneficiaries":{"applicability":"not_applicable"},"transferEvidence":"pod_tod","verifiedAsOf":"2026-06-01"}`,
					wantSubstr: []string{"ownership_edge", "policy:key-a", "policy:key-b"},
				},
			}

			for _, tc := range danglingCases {
				t.Run(tc.name, func(t *testing.T) {
					h, st := backend.open(t)
					seedAuditBaseEntities(t, ctx, h)
					rowBytes := makeRawOwnershipEnvelopeRow(t, 1, 1, tc.payload)
					if err := st.Update(ctx, func(w household.Writer) error {
						return w.Put(storage.K(tc.collection, tc.key), rowBytes)
					}); err != nil {
						t.Fatalf("inject %s: %v", tc.name, err)
					}
					_, err := h.AuditHouseholdOwnership(ctx, planning.OwnershipAuditRequest{})
					if err == nil {
						t.Fatalf("AuditHouseholdOwnership(%s) succeeded, want fail-closed error", tc.name)
					}
					for _, sub := range tc.wantSubstr {
						if !strings.Contains(err.Error(), sub) {
							t.Fatalf("err %q missing %q", err.Error(), sub)
						}
					}
				})
			}

			// 2. Future schemaVersion (v99) fails closed wrapping ErrUnsupportedSchemaVersion.
			futureCases := []struct {
				name       string
				collection string
				key        string
				payload    string
				wantLoc    string
			}{
				{
					name:       "future_entity",
					collection: "householdentity",
					key:        "future-ent",
					payload:    `{"id":"future-ent","kind":"person","displayName":"Future"}`,
					wantLoc:    "household_entity",
				},
				{
					name:       "future_instrument",
					collection: "estateinstrument",
					key:        "future-inst",
					payload:    `{"id":"future-inst","kind":"will","subjectRefs":["entity:alex"],"appointments":[]}`,
					wantLoc:    "estate_instrument",
				},
				{
					name:       "future_edge",
					collection: "ownershipedge",
					key:        "policy:future-edge",
					payload:    `{"assetRef":"policy:future-edge","currentTitling":{"kind":"individual","holderRefs":["entity:alex"]},"targetTitling":{"kind":"individual","holderRefs":["entity:alex"]},"fundingStatus":"intentionally_outside","owners":[{"entityRef":"entity:alex","bps":10000}]}`,
					wantLoc:    "ownership_edge",
				},
				{
					name:       "future_insurance_policy",
					collection: "insurancepolicy",
					key:        "future-pol",
					payload:    `{"id":"future-pol","kind":"umbrella","carrier":"FutureCo","policyNumber":"F-1","employerSponsored":false,"insuredEntityId":"alex","ownerEntityId":"alex","coverageAmount":"$1,000,000.00","deductible":"$0.00","annualPremium":"$500.00","renewalDate":"2027-01-01"}`,
					wantLoc:    "insurance_policy",
				},
			}
			for _, tc := range futureCases {
				t.Run(tc.name, func(t *testing.T) {
					h, st := backend.open(t)
					seedAuditBaseEntities(t, ctx, h)
					rowBytes := makeRawOwnershipEnvelopeRow(t, 99, 1, tc.payload)
					if err := st.Update(ctx, func(w household.Writer) error {
						return w.Put(storage.K(tc.collection, tc.key), rowBytes)
					}); err != nil {
						t.Fatalf("inject %s: %v", tc.name, err)
					}
					_, err := h.AuditHouseholdOwnership(ctx, planning.OwnershipAuditRequest{})
					if !errors.Is(err, planning.ErrUnsupportedSchemaVersion) {
						t.Fatalf("err = %v, want ErrUnsupportedSchemaVersion", err)
					}
					if !strings.Contains(err.Error(), tc.wantLoc) || !strings.Contains(err.Error(), tc.key) {
						t.Fatalf("err %q missing record location (%s, %s)", err.Error(), tc.wantLoc, tc.key)
					}
				})
			}

			// 3. Cancelled context fails cleanly.
			t.Run("canceled_context", func(t *testing.T) {
				h, _ := backend.open(t)
				cctx, cancel := context.WithCancel(ctx)
				cancel()
				if _, err := h.AuditHouseholdOwnership(cctx, planning.OwnershipAuditRequest{}); !errors.Is(err, context.Canceled) {
					t.Fatalf("canceled audit err = %v, want context.Canceled", err)
				}
			})
		})
	}
}

func TestOwnershipAuditNativeInsurancePolicyAndExternalCompat(t *testing.T) {
	ctx := t.Context()
	for _, backend := range ownershipTestBackends() {
		t.Run(backend.name, func(t *testing.T) {
			h, _ := backend.open(t)
			seedAuditBaseEntities(t, ctx, h)

			// 1. Pre-existing household-declared external policy:* edges (both slug and non-slug)
			// remain valid without triggering unresolved_asset.
			for _, ref := range []planning.AssetRef{"policy:external-legacy-1", "policy:Carrier%2FEXT%2342"} {
				if _, err := h.SaveOwnershipEdge(ctx, planning.SaveOwnershipEdgeRequest{
					Payload: planning.OwnershipEdge{
						AssetRef:       ref,
						CurrentTitling: planning.OwnershipTitle{Kind: planning.OwnershipTitleIndividual, HolderRefs: []planning.AssetRef{"entity:alex"}},
						TargetTitling:  planning.OwnershipTitle{Kind: planning.OwnershipTitleIndividual, HolderRefs: []planning.AssetRef{"entity:alex"}},
						FundingStatus:  planning.OwnershipFundingIntentionallyOutside,
						Owners:         []planning.OwnershipShare{{EntityRef: "entity:alex", Bps: 10000}},
						Beneficiaries: planning.BeneficiaryDesignations{
							Applicability: planning.BeneficiaryApplicabilityDesignated,
							Primary:       []planning.OwnershipShare{{EntityRef: "entity:ren", Bps: 10000}},
							Contingent:    []planning.OwnershipShare{{EntityRef: "entity:elm", Bps: 10000}},
						},
						VerifiedAsOf: "2026-06-01",
					},
					EffectiveAt: "2026-06-01",
				}); err != nil {
					t.Fatalf("SaveOwnershipEdge(%s): %v", ref, err)
				}
			}
			extAudit, err := h.AuditHouseholdOwnership(ctx, planning.OwnershipAuditRequest{})
			if err != nil {
				t.Fatalf("AuditHouseholdOwnership(external): %v", err)
			}
			if !extAudit.Complete || extAudit.AssetsReviewed != 2 || len(extAudit.Findings) != 0 {
				t.Fatalf("external policy:* audit = %+v, want complete with 2 assets and 0 findings", extAudit)
			}

			// 2. Saving a native InsurancePolicy without an OwnershipEdge emits missing_ownership_edge.
			polEnv, err := h.SaveInsurancePolicy(ctx, planning.SaveInsurancePolicyRequest{
				Payload: planning.InsurancePolicy{
					ID:                "term-native-1",
					Kind:              planning.InsurancePolicyTermLife,
					Carrier:           "Acme Life",
					PolicyNumber:      "TL-100",
					EmployerSponsored: false,
					InsuredEntityID:   "alex",
					OwnerEntityID:     "alex",
					CoverageAmount:    planning.USDFromCents(100000000),
					Deductible:        planning.USDFromCents(0),
					AnnualPremium:     planning.USDFromCents(180000),
					RenewalDate:       "2027-06-01",
					TermEndDate:       "2046-06-01",
				},
				EffectiveAt: "2026-06-01",
			})
			if err != nil {
				t.Fatalf("SaveInsurancePolicy: %v", err)
			}
			uncoveredAudit, err := h.AuditHouseholdOwnership(ctx, planning.OwnershipAuditRequest{})
			if err != nil {
				t.Fatalf("AuditHouseholdOwnership(uncovered): %v", err)
			}
			if uncoveredAudit.Complete || uncoveredAudit.AssetsReviewed != 3 {
				t.Fatalf("uncovered audit = %+v, want incomplete with 3 assets", uncoveredAudit)
			}
			wantMissing := []planning.OwnershipAuditFinding{
				{Ref: "policy:term-native-1", Code: planning.OwnershipFindingMissingEdge, Path: ""},
			}
			if !reflect.DeepEqual(uncoveredAudit.Findings, wantMissing) {
				t.Fatalf("uncovered findings = %+v, want %+v", uncoveredAudit.Findings, wantMissing)
			}

			// 3. Adding a verified OwnershipEdge for policy:term-native-1 clears missing_ownership_edge.
			if _, err := h.SaveOwnershipEdge(ctx, planning.SaveOwnershipEdgeRequest{
				Payload: planning.OwnershipEdge{
					AssetRef:       "policy:term-native-1",
					CurrentTitling: planning.OwnershipTitle{Kind: planning.OwnershipTitleIndividual, HolderRefs: []planning.AssetRef{"entity:alex"}},
					TargetTitling:  planning.OwnershipTitle{Kind: planning.OwnershipTitleIndividual, HolderRefs: []planning.AssetRef{"entity:alex"}},
					FundingStatus:  planning.OwnershipFundingIntentionallyOutside,
					Owners:         []planning.OwnershipShare{{EntityRef: "entity:alex", Bps: 10000}},
					Beneficiaries: planning.BeneficiaryDesignations{
						Applicability: planning.BeneficiaryApplicabilityDesignated,
						Primary:       []planning.OwnershipShare{{EntityRef: "entity:ren", Bps: 10000}},
						Contingent:    []planning.OwnershipShare{{EntityRef: "entity:elm", Bps: 10000}},
					},
					VerifiedAsOf: "2026-06-02",
				},
				EffectiveAt: "2026-06-02",
			}); err != nil {
				t.Fatalf("SaveOwnershipEdge(policy:term-native-1): %v", err)
			}
			coveredAudit, err := h.AuditHouseholdOwnership(ctx, planning.OwnershipAuditRequest{})
			if err != nil {
				t.Fatalf("AuditHouseholdOwnership(covered): %v", err)
			}
			if !coveredAudit.Complete || coveredAudit.AssetsReviewed != 3 || len(coveredAudit.Findings) != 0 {
				t.Fatalf("covered audit = %+v, want complete with 3 assets and 0 findings", coveredAudit)
			}

			// 4. Archiving the native InsurancePolicy while the OwnershipEdge remains active emits unresolved_asset.
			if _, err := h.ArchiveInsurancePolicy(ctx, planning.ArchiveInsurancePolicyRequest{
				ID:               "term-native-1",
				EffectiveAt:      "2026-06-05",
				ExpectedRevision: polEnv.Revision,
			}); err != nil {
				t.Fatalf("ArchiveInsurancePolicy: %v", err)
			}
			archivedAudit, err := h.AuditHouseholdOwnership(ctx, planning.OwnershipAuditRequest{})
			if err != nil {
				t.Fatalf("AuditHouseholdOwnership(archived): %v", err)
			}
			if archivedAudit.Complete || archivedAudit.AssetsReviewed != 3 {
				t.Fatalf("archived audit = %+v, want incomplete with 3 assets", archivedAudit)
			}
			wantUnresolved := []planning.OwnershipAuditFinding{
				{Ref: "policy:term-native-1", Code: planning.OwnershipFindingUnresolvedAsset, Path: "/assetRef"},
			}
			if !reflect.DeepEqual(archivedAudit.Findings, wantUnresolved) {
				t.Fatalf("archived findings = %+v, want %+v", archivedAudit.Findings, wantUnresolved)
			}
		})
	}
}
