package main

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/planning"
)

func TestOwnershipGoAndBinaryParity(t *testing.T) {
	c := isolatedCLI(t)
	ctx := context.Background()

	// Seed two identical synthetic households: one mutated via Go API and one via
	// the installed planfi CLI binary, then compare exact JSON outputs and error envelopes.
	goDB := filepath.Join(c.dir, "go-ownership.sqlite")
	cliDB := filepath.Join(c.dir, "cli-ownership.sqlite")

	// Seed identical prerequisite property + retirement IRA ($10.07) + legacy escaped ID account in both DBs.
	seedPrereqs := func(dbPath string) {
		t.Helper()
		h, err := planning.Open(ctx, dbPath)
		if err != nil {
			if strings.Contains(err.Error(), "this build omits SQLite") {
				t.Skip("SQLite disabled under planfi_nosqlite build tag")
			}
			t.Fatalf("open %s: %v", dbPath, err)
		}
		defer h.Close()

		if _, err := h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{
			Property: planning.RealEstateProperty{
				ID:                        "home",
				Name:                      "Elm Street Home",
				Kind:                      "primary_residence",
				Owner:                     "Alex & Ren",
				PurchaseDate:              "2020-05-01",
				PurchasePrice:             planning.USDFromCents(550000_00),
				PrimaryResidenceStartDate: "2020-05-01",
				PrimaryResidenceEndDate:   "2026-06-01",
			},
		}); err != nil {
			t.Fatalf("SaveRealEstateProperty: %v", err)
		}
		if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
			Account: planning.InvestmentAccount{
				ID:          "A:B 1",
				Name:        "Alex Roth IRA",
				Owners:      []string{"Alex"},
				Institution: "Example Custodian",
				Kind:        "roth-ira",
				AsOf:        "2026-06-01",
				Balance:     planning.KnownBalance(planning.USDFromCents(10_07)),
			},
		}); err != nil {
			t.Fatalf("SaveInvestmentAccount: %v", err)
		}
	}
	seedPrereqs(goDB)
	seedPrereqs(cliDB)

	cliOp := func(op, body string) json.RawMessage {
		t.Helper()
		return operationResult(t, c, body, "--db", cliDB, "ops", op, "-")
	}
	type cliErrDetail struct {
		Code, Message, Path, Pointer string
	}
	cliErr := func(op, body string) cliErrDetail {
		t.Helper()
		out, err := c.call(body, "--json", "--db", cliDB, "ops", op, "-")
		if err == nil {
			t.Fatalf("expected CLI error for %s, got success: %s", op, out)
		}
		var env envelope
		if uerr := json.Unmarshal([]byte(out), &env); uerr != nil || env.APIVersion != 1 || env.OK || env.Error == nil {
			t.Fatalf("invalid error envelope for %s: %s (unmarshal=%v)", op, out, uerr)
		}
		return cliErrDetail{
			Code:    env.Error.Code,
			Message: env.Error.Message,
			Path:    env.Error.Path,
			Pointer: env.Error.Pointer,
		}
	}

	h, err := planning.Open(ctx, goDB)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()

	// 1. Entities: Alex, Ren, Kit, Jo, Elm Trust.
	entities := []planning.HouseholdEntity{
		{ID: "alex", Kind: planning.HouseholdEntityPerson, DisplayName: "Alex Rivera"},
		{ID: "ren", Kind: planning.HouseholdEntityPerson, DisplayName: "Ren Rivera"},
		{ID: "kit", Kind: planning.HouseholdEntityPerson, DisplayName: "Kit Rivera"},
		{ID: "jo", Kind: planning.HouseholdEntityPerson, DisplayName: "Jo Rivera"},
		{ID: "elm", Kind: planning.HouseholdEntityTrust, DisplayName: "Elm Family Revocable Trust"},
	}
	for _, ent := range entities {
		req := planning.SaveHouseholdEntityRequest{Payload: ent, EffectiveAt: "2026-06-01"}
		goEnv, err := h.SaveHouseholdEntity(ctx, req)
		if err != nil {
			t.Fatalf("Go SaveHouseholdEntity(%s): %v", ent.ID, err)
		}
		reqBytes, _ := json.Marshal(req)
		cliRaw := cliOp("save-household-entity", string(reqBytes))
		var cliEnv planning.VersionedEnvelope[planning.HouseholdEntity]
		if err := json.Unmarshal(cliRaw, &cliEnv); err != nil {
			t.Fatal(err)
		}
		if cliEnv.Revision != goEnv.Revision || cliEnv.Status != goEnv.Status || cliEnv.Payload != goEnv.Payload {
			t.Fatalf("entity %s mismatch: go=%+v cli=%+v", ent.ID, goEnv, cliEnv)
		}
	}

	// Verify list-household-entities & get-household-entity parity.
	goEnts, err := h.ListHouseholdEntities(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var cliEnts []planning.VersionedEnvelope[planning.HouseholdEntity]
	if err := json.Unmarshal(cliOp("list-household-entities", `{}`), &cliEnts); err != nil {
		t.Fatal(err)
	}
	if len(cliEnts) != len(goEnts) {
		t.Fatalf("list-household-entities len mismatch: go=%d cli=%d", len(goEnts), len(cliEnts))
	}
	for i := range goEnts {
		if cliEnts[i].Payload != goEnts[i].Payload || cliEnts[i].Revision != goEnts[i].Revision {
			t.Fatalf("list-household-entities[%d] mismatch: go=%+v cli=%+v", i, goEnts[i], cliEnts[i])
		}
	}

	// 2. Estate instruments: joint trust + will naming Jo guardian of Kit.
	trustReq := planning.SaveEstateInstrumentRequest{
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
	}
	willReq := planning.SaveEstateInstrumentRequest{
		EffectiveAt: "2026-06-01",
		Payload: planning.EstateInstrument{
			ID:          "alex-will",
			Kind:        planning.EstateInstrumentWill,
			SubjectRefs: []planning.AssetRef{"entity:alex"},
			Appointments: []planning.EstateAppointment{
				{Role: planning.EstateRoleExecutor, EntityRef: "entity:ren", Priority: 1},
				{Role: planning.EstateRoleGuardian, EntityRef: "entity:jo", Priority: 1, WardRef: "entity:kit"},
			},
		},
	}
	for _, req := range []planning.SaveEstateInstrumentRequest{trustReq, willReq} {
		if _, err := h.SaveEstateInstrument(ctx, req); err != nil {
			t.Fatalf("Go SaveEstateInstrument(%s): %v", req.Payload.ID, err)
		}
		rawReq, _ := json.Marshal(req)
		cliOp("save-estate-instrument", string(rawReq))
	}
	goInsts, err := h.ListEstateInstruments(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var cliInsts []planning.VersionedEnvelope[planning.EstateInstrument]
	if err := json.Unmarshal(cliOp("list-estate-instruments", `{}`), &cliInsts); err != nil {
		t.Fatal(err)
	}
	if len(cliInsts) != len(goInsts) {
		t.Fatalf("list-estate-instruments len mismatch: go=%d cli=%d", len(goInsts), len(cliInsts))
	}

	// 3. Ownership edges: June 1 pending home deed + legacy escaped Roth IRA (account:A%3AB%201).
	homePendingReq := planning.SaveOwnershipEdgeRequest{
		EffectiveAt: "2026-06-01",
		Payload: planning.OwnershipEdge{
			AssetRef:         "property:home",
			CurrentTitling:   planning.OwnershipTitle{Kind: planning.OwnershipTitleJoint, HolderRefs: []planning.AssetRef{"entity:alex", "entity:ren"}},
			TargetTitling:    planning.OwnershipTitle{Kind: planning.OwnershipTitleTrust, HolderRefs: []planning.AssetRef{"entity:elm"}},
			FundingStatus:    planning.OwnershipFundingPending,
			Owners:           []planning.OwnershipShare{{EntityRef: "entity:alex", Bps: 5000}, {EntityRef: "entity:ren", Bps: 5000}},
			Beneficiaries:    planning.BeneficiaryDesignations{Applicability: planning.BeneficiaryApplicabilityNotApplicable},
			TransferEvidence: planning.TransferEvidenceSurvivorship,
			VerifiedAsOf:     "2026-06-01",
		},
	}
	iraReq := planning.SaveOwnershipEdgeRequest{
		EffectiveAt: "2026-06-01",
		Payload: planning.OwnershipEdge{
			AssetRef:       "account:A%3AB%201",
			CurrentTitling: planning.OwnershipTitle{Kind: planning.OwnershipTitleIndividual, HolderRefs: []planning.AssetRef{"entity:alex"}},
			TargetTitling:  planning.OwnershipTitle{Kind: planning.OwnershipTitleIndividual, HolderRefs: []planning.AssetRef{"entity:alex"}},
			FundingStatus:  planning.OwnershipFundingIntentionallyOutside,
			Owners:         []planning.OwnershipShare{{EntityRef: "entity:alex", Bps: 10000}},
			Beneficiaries: planning.BeneficiaryDesignations{
				Applicability: planning.BeneficiaryApplicabilityDesignated,
				Primary:       []planning.OwnershipShare{{EntityRef: "entity:ren", Bps: 10000}},
				Contingent:    []planning.OwnershipShare{{EntityRef: "entity:kit", Bps: 10000}},
			},
			VerifiedAsOf: "2026-06-01",
		},
	}
	for _, req := range []planning.SaveOwnershipEdgeRequest{homePendingReq, iraReq} {
		if _, err := h.SaveOwnershipEdge(ctx, req); err != nil {
			t.Fatalf("Go SaveOwnershipEdge(%s): %v", req.Payload.AssetRef, err)
		}
		rawReq, _ := json.Marshal(req)
		cliOp("save-ownership-edge", string(rawReq))
	}

	// Compare June 1 audit byte-for-byte between Go and CLI binary.
	goAudit1, err := h.AuditHouseholdOwnership(ctx, planning.OwnershipAuditRequest{})
	if err != nil {
		t.Fatal(err)
	}
	goAudit1Bytes, _ := json.Marshal(goAudit1)
	cliAudit1Raw := cliOp("audit-ownership", `{}`)
	if !bytes.Equal(goAudit1Bytes, cliAudit1Raw) {
		t.Fatalf("June 1 audit mismatch:\nGo : %s\nCLI: %s", string(goAudit1Bytes), string(cliAudit1Raw))
	}
	if !goAudit1.Complete || goAudit1.AssetsReviewed != 2 || len(goAudit1.Findings) != 2 {
		t.Fatalf("unexpected June 1 audit: %+v", goAudit1)
	}

	// 4. June 2 deed update (expectedRevision: "1" -> "2"): pending clears while $10.07 IRA valuation stays intact.
	homeFundedReq := planning.SaveOwnershipEdgeRequest{
		EffectiveAt:      "2026-06-02",
		ExpectedRevision: "1",
		Payload: planning.OwnershipEdge{
			AssetRef:         "property:home",
			CurrentTitling:   planning.OwnershipTitle{Kind: planning.OwnershipTitleTrust, HolderRefs: []planning.AssetRef{"entity:elm"}},
			TargetTitling:    planning.OwnershipTitle{Kind: planning.OwnershipTitleTrust, HolderRefs: []planning.AssetRef{"entity:elm"}},
			FundingStatus:    planning.OwnershipFundingFunded,
			Owners:           []planning.OwnershipShare{{EntityRef: "entity:elm", Bps: 10000}},
			Beneficiaries:    planning.BeneficiaryDesignations{Applicability: planning.BeneficiaryApplicabilityNotApplicable},
			TransferEvidence: planning.TransferEvidenceNone,
			VerifiedAsOf:     "2026-06-02",
		},
	}
	if _, err := h.SaveOwnershipEdge(ctx, homeFundedReq); err != nil {
		t.Fatal(err)
	}
	rawFunded, _ := json.Marshal(homeFundedReq)
	cliOp("save-ownership-edge", string(rawFunded))

	goAudit2, err := h.AuditHouseholdOwnership(ctx, planning.OwnershipAuditRequest{})
	if err != nil {
		t.Fatal(err)
	}
	goAudit2Bytes, _ := json.Marshal(goAudit2)
	cliAudit2Raw := cliOp("audit-ownership", `{}`)
	if !bytes.Equal(goAudit2Bytes, cliAudit2Raw) {
		t.Fatalf("June 2 audit mismatch:\nGo : %s\nCLI: %s", string(goAudit2Bytes), string(cliAudit2Raw))
	}
	if !goAudit2.Complete || goAudit2.AssetsReviewed != 2 || len(goAudit2.Findings) != 1 || goAudit2.Findings[0].Code != planning.OwnershipFindingIndividualRecorded {
		t.Fatalf("unexpected June 2 audit: %+v", goAudit2)
	}

	// Verify $10.07 Roth IRA balance was not mutated.
	acctRaw := cliOp("get-investment-account", `{"account":"A:B 1"}`)
	var acctDetail planning.InvestmentAccountDetail
	if err := json.Unmarshal(acctRaw, &acctDetail); err != nil {
		t.Fatal(err)
	}
	if bal, ok := acctDetail.Account.Balance.Value(); !ok || bal != planning.USDFromCents(10_07) {
		t.Fatalf("Roth IRA balance mutated: %+v", acctDetail.Account.Balance)
	}

	// 5. Verify canonical error codes and JSON Pointers across CLI binary.
	dupErr := cliErr("save-household-entity", `{"effectiveAt":"2026-06-02","payload":{"id":"alex","kind":"person","displayName":"Alex"}}`)
	if dupErr.Code != "already_exists" {
		t.Fatalf("duplicate entity error = %+v, want already_exists", dupErr)
	}
	notFoundErr := cliErr("get-ownership-edge", `{"assetRef":"policy:nonexistent"}`)
	if notFoundErr.Code != "not_found" {
		t.Fatalf("missing edge error = %+v, want not_found", notFoundErr)
	}
	conflictErr := cliErr("archive-ownership-edge", `{"assetRef":"property:home","effectiveAt":"2026-06-03","expectedRevision":"1"}`)
	if conflictErr.Code != "revision_conflict" {
		t.Fatalf("stale archive edge error = %+v, want revision_conflict", conflictErr)
	}
	bpsErr := cliErr("save-ownership-edge", `{"effectiveAt":"2026-06-02","payload":{"assetRef":"policy:split","currentTitling":{"kind":"individual","holderRefs":["entity:alex"]},"targetTitling":{"kind":"individual","holderRefs":["entity:alex"]},"fundingStatus":"intentionally_outside","owners":[{"entityRef":"entity:alex","bps":10000}],"beneficiaries":{"applicability":"designated","primary":[{"entityRef":"entity:ren","bps":3333},{"entityRef":"entity:kit","bps":3333},{"entityRef":"entity:jo","bps":3335}]}}}`)
	if bpsErr.Code != "invalid_input" || bpsErr.Pointer != "/payload/beneficiaries/primary" {
		t.Fatalf("10001 bps error = %+v, want invalid_input at /payload/beneficiaries/primary", bpsErr)
	}

	// 6. Verify archive lifecycle + existing apiVersion: 1 consumers remain intact.
	goArchived, err := h.ArchiveOwnershipEdge(ctx, planning.ArchiveOwnershipEdgeRequest{
		AssetRef:         "property:home",
		EffectiveAt:      "2026-06-03",
		ExpectedRevision: "2",
	})
	if err != nil {
		t.Fatal(err)
	}
	archivedEdge := cliOp("archive-ownership-edge", `{"assetRef":"property:home","effectiveAt":"2026-06-03","expectedRevision":"2"}`)
	var archivedEnv planning.VersionedEnvelope[planning.OwnershipEdge]
	if err := json.Unmarshal(archivedEdge, &archivedEnv); err != nil {
		t.Fatal(err)
	}
	if archivedEnv.Status != planning.EnvelopeStatusTombstoned || archivedEnv.Revision != "3" || archivedEnv.Status != goArchived.Status || archivedEnv.Revision != goArchived.Revision {
		t.Fatalf("unexpected archived edge envelope: go=%+v cli=%+v", goArchived, archivedEnv)
	}

	// Existing apiVersion: 1 forecast + household-state consumers continue to work unchanged.
	sampleForecast := c.must("", "ops", "sample", "forecast")
	forecastRaw := operationResult(t, c, sampleForecast, "ops", "forecast", "-")
	var rows []planning.MonthBalance
	if err := json.Unmarshal(forecastRaw, &rows); err != nil || len(rows) != 13 {
		t.Fatalf("existing apiVersion: 1 forecast consumer failed: len=%d err=%v", len(rows), err)
	}
	goState, err := h.StateSummary(ctx)
	if err != nil {
		t.Fatal(err)
	}
	stateRaw := cliOp("household-state", `{}`)
	var state planning.HouseholdState
	if err := json.Unmarshal(stateRaw, &state); err != nil {
		t.Fatal(err)
	}
	// Dual-table counts: 5 current+5 rev entities = 10; 2 current+2 rev instruments = 4;
	// 1 active current + 4 rev edges (3 for home incl. tombstone + 1 for ira) = 5.
	if state.HouseholdEntities.Count != 10 || state.EstateInstruments.Count != 4 || state.OwnershipEdges.Count != 5 {
		t.Fatalf("unexpected HouseholdState C1 counts: entities=%d instruments=%d edges=%d",
			state.HouseholdEntities.Count, state.EstateInstruments.Count, state.OwnershipEdges.Count)
	}
	if state.HouseholdEntities.Count != goState.HouseholdEntities.Count ||
		state.EstateInstruments.Count != goState.EstateInstruments.Count ||
		state.OwnershipEdges.Count != goState.OwnershipEdges.Count {
		t.Fatalf("Go vs CLI HouseholdState C1 count mismatch: go=%+v cli=%+v", goState, state)
	}
}
