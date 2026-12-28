package planning_test

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
	"github.com/KameronKales/planfi-cli/planning"
)

const (
	testDocSHA1 = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	testDocSHA2 = "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"
	testDocSHA3 = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
)

func openDocumentTestHousehold(t *testing.T, backend string) (*planning.Household, household.Store) {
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
		path := filepath.Join(t.TempDir(), "documents.sqlite")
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

func countCollectionRows(t *testing.T, st household.Store, collection string, prefix ...string) int {
	t.Helper()
	var n int
	if err := st.View(t.Context(), func(r household.Reader) error {
		rows, err := r.Scan(collection, household.ScanOptions{Prefix: prefix})
		if err != nil {
			return err
		}
		n = len(rows)
		return nil
	}); err != nil {
		t.Fatalf("scan %s: %v", collection, err)
	}
	return n
}

func seedDocumentNativeTargets(t *testing.T, h *planning.Household) {
	t.Helper()
	ctx := t.Context()

	if _, err := h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{
		Property: planning.RealEstateProperty{
			ID:                        "home",
			Name:                      "Primary Residence",
			Kind:                      "primary_residence",
			Owner:                     "Ren Rivera",
			PurchaseDate:              "2020-05-01",
			PurchasePrice:             planning.USDFromCents(60000000),
			PrimaryResidenceStartDate: "2020-05-01",
			PrimaryResidenceEndDate:   "2026-05-01",
		},
	}); err != nil {
		t.Fatalf("SaveRealEstateProperty(home): %v", err)
	}

	if _, err := h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
		Payload: planning.HouseholdEntity{
			ID:          "ren",
			Kind:        planning.HouseholdEntityPerson,
			DisplayName: "Ren Rivera",
		},
		EffectiveAt: "2026-05-01",
	}); err != nil {
		t.Fatalf("SaveHouseholdEntity(ren): %v", err)
	}

	if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID:          "ira-1",
			Name:        "Ren Traditional IRA",
			Owners:      []string{"Ren"},
			Institution: "Example Brokerage",
			Kind:        "traditional-ira",
			AsOf:        "2026-05-01",
			Balance:     planning.KnownBalance(planning.USDFromCents(12500000)),
		},
	}); err != nil {
		t.Fatalf("SaveInvestmentAccount(ira-1): %v", err)
	}

	shares100, err := planning.ParseShareQuantity("100")
	if err != nil {
		t.Fatalf("ParseShareQuantity: %v", err)
	}
	if _, err := h.SaveEquityGrant(ctx, planning.SaveEquityGrantRequest{
		Grant: planning.EquityGrant{
			ID:          "rsu-1",
			Kind:        "rsu",
			Symbol:      "ACME",
			Owner:       "Ren Rivera",
			GrantDate:   "2025-05-01",
			TotalShares: shares100,
			VestingSchedule: []planning.EquityVestTranche{
				{ID: "t1", VestDate: "2026-05-01", Shares: shares100},
			},
		},
	}); err != nil {
		t.Fatalf("SaveEquityGrant(rsu-1): %v", err)
	}
}

func TestDocumentRefAndAdvisorContactLifecycle(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			h, st := openDocumentTestHousehold(t, backend)
			seedDocumentNativeTargets(t, h)

			// Empty lists must return non-nil [] (JSON "[]", never "null").
			emptyDocs, err := h.ListDocumentRefs(ctx, planning.ListDocumentRefsRequest{})
			if err != nil || emptyDocs == nil || len(emptyDocs) != 0 {
				t.Fatalf("empty ListDocumentRefs = (%#v, %v)", emptyDocs, err)
			}
			if raw, err := json.Marshal(emptyDocs); err != nil || string(raw) != "[]" {
				t.Fatalf("empty ListDocumentRefs JSON = %q (%v)", string(raw), err)
			}
			emptyAdvs, err := h.ListAdvisorContacts(ctx, planning.ListAdvisorContactsRequest{})
			if err != nil || emptyAdvs == nil || len(emptyAdvs) != 0 {
				t.Fatalf("empty ListAdvisorContacts = (%#v, %v)", emptyAdvs, err)
			}
			if raw, err := json.Marshal(emptyAdvs); err != nil || string(raw) != "[]" {
				t.Fatalf("empty ListAdvisorContacts JSON = %q (%v)", string(raw), err)
			}

			// C1 instrument may record a previously unresolved doc:deed-a sourceDocId before the document arrives.
			instEnv, err := h.SaveEstateInstrument(ctx, planning.SaveEstateInstrumentRequest{
				Payload: planning.EstateInstrument{
					ID:          "ren-will",
					Kind:        planning.EstateInstrumentWill,
					SubjectRefs: []planning.AssetRef{"entity:ren"},
				},
				EffectiveAt: "2026-05-01",
				SourceDocID: "doc:deed-a",
			})
			if err != nil || instEnv.SourceDocID != "doc:deed-a" {
				t.Fatalf("SaveEstateInstrument with pre-C2 doc ref: (%+v, %v)", instEnv, err)
			}

			// Creating an AdvisorContact pointing to doc:deed-a before deed-a exists must fail at /payload/linkedRefs/0.
			if _, err := h.SaveAdvisorContact(ctx, planning.SaveAdvisorContactRequest{
				Payload: planning.AdvisorContact{
					ID:         "pat",
					Role:       planning.AdvisorRoleEstateAttorney,
					Name:       "Pat Lee",
					LinkedRefs: []planning.AssetRef{"doc:deed-a"},
				},
				EffectiveAt: "2026-05-01",
			}); !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("expected ErrInvalidInput for unresolved doc:deed-a, got %v", err)
			} else if ptr, _ := contractjson.Pointer(err); ptr != "/payload/linkedRefs/0" {
				t.Fatalf("expected pointer /payload/linkedRefs/0, got %q (%v)", ptr, err)
			}
			if n := countCollectionRows(t, st, "v1/advisorcontactrev", "pat"); n != 0 {
				t.Fatalf("failed advisor create appended %d revisions, want 0", n)
			}

			// AC-1 fixture: deed deed-a -> property:home.
			deed := planning.DocumentRef{
				ID:            "deed-a",
				Kind:          planning.DocumentKindDeed,
				Title:         "Demo home deed",
				URI:           "file:///demo/home-deed.pdf",
				SHA256:        testDocSHA1,
				EffectiveDate: "2026-05-01",
				VerifiedAt:    "2026-05-02T12:00:00Z",
				LinkedRefs:    []planning.AssetRef{"property:home"},
			}
			docRev1, err := h.SaveDocumentRef(ctx, planning.SaveDocumentRefRequest{
				Payload:       deed,
				EffectiveAt:   "2026-05-01",
				ActorEntityID: "entity:ren",
				SourceDocID:   "doc:intake-2026",
				ProposalID:    "prop-doc-1",
			})
			if err != nil {
				t.Fatalf("SaveDocumentRef(deed-a): %v", err)
			}
			if docRev1.SchemaVersion != 1 || docRev1.Revision != "1" || docRev1.Status != planning.EnvelopeStatusActive ||
				docRev1.EffectiveAt != "2026-05-01" || docRev1.RecordedAt == "" ||
				docRev1.ActorEntityID != "entity:ren" || docRev1.SourceDocID != "doc:intake-2026" || docRev1.ProposalID != "prop-doc-1" {
				t.Fatalf("unexpected deed-a rev 1 envelope: %+v", docRev1)
			}
			if !reflect.DeepEqual(docRev1.Payload, deed) {
				t.Fatalf("deed-a payload mismatch:\ngot:  %+v\nwant: %+v", docRev1.Payload, deed)
			}

			// GetDocumentRef resolves the previously unresolved C1 doc:deed-a reference and round-trips digest verbatim.
			gotDoc, err := h.GetDocumentRef(ctx, planning.GetDocumentRefRequest{ID: "deed-a"})
			if err != nil || !reflect.DeepEqual(gotDoc, docRev1) {
				t.Fatalf("GetDocumentRef(deed-a) = (%+v, %v), want %+v", gotDoc, err, docRev1)
			}

			// AC-1 fixture: estate attorney pat -> doc:deed-a (now resolves!).
			pat := planning.AdvisorContact{
				ID:         "pat",
				Role:       planning.AdvisorRoleEstateAttorney,
				Name:       "Pat Lee",
				Firm:       "River Law LLP",
				Email:      "pat@example.invalid",
				Phone:      "555-0100",
				Notes:      "Drafted deed and estate package.",
				LinkedRefs: []planning.AssetRef{"doc:deed-a"},
			}
			patRev1, err := h.SaveAdvisorContact(ctx, planning.SaveAdvisorContactRequest{
				Payload:       pat,
				EffectiveAt:   "2026-05-01",
				ActorEntityID: "entity:ren",
				SourceDocID:   "doc:deed-a",
				ProposalID:    "prop-adv-1",
			})
			if err != nil {
				t.Fatalf("SaveAdvisorContact(pat): %v", err)
			}
			if patRev1.SchemaVersion != 1 || patRev1.Revision != "1" || patRev1.Status != planning.EnvelopeStatusActive ||
				!reflect.DeepEqual(patRev1.Payload, pat) {
				t.Fatalf("unexpected pat rev 1: %+v", patRev1)
			}
			gotPat, err := h.GetAdvisorContact(ctx, planning.GetAdvisorContactRequest{ID: "pat"})
			if err != nil || !reflect.DeepEqual(gotPat, patRev1) {
				t.Fatalf("GetAdvisorContact(pat) = (%+v, %v)", gotPat, err)
			}

			// Save additional DocumentRefs (capital_improvement, 1040, poa, household-wide empty linkedRefs, declared policy/other).
			for _, extra := range []planning.DocumentRef{
				{
					ID:            "roof-2026",
					Kind:          planning.DocumentKindCapitalImprovement,
					Title:         "Roof replacement invoice",
					URI:           "file:///C:/docs/roof-2026.pdf",
					SHA256:        testDocSHA2,
					EffectiveDate: "2026-05-10",
					LinkedRefs:    []planning.AssetRef{"property:home", "other:contractor-warranty"},
				},
				{
					ID:            "return-2025",
					Kind:          planning.DocumentKind1040,
					Title:         "2025 Federal 1040",
					URI:           "file:///demo/1040-2025.pdf",
					SHA256:        testDocSHA3,
					EffectiveDate: "2026-04-15",
					TaxYear:       2025,
					LinkedRefs:    []planning.AssetRef{"entity:ren", "grant:rsu-1", "account:ira-1"},
				},
				{
					ID:            "a-household-poa",
					Kind:          planning.DocumentKindPOA,
					Title:         "Financial POA",
					URI:           "file:///demo/poa-fin.pdf",
					SHA256:        testDocSHA1,
					EffectiveDate: "2026-05-01",
					ExpiresOn:     "2030-05-01",
					POAType:       planning.POATypeFinancial,
					LinkedRefs:    []planning.AssetRef{},
				},
			} {
				if _, err := h.SaveDocumentRef(ctx, planning.SaveDocumentRefRequest{
					Payload:     extra,
					EffectiveAt: "2026-05-10",
				}); err != nil {
					t.Fatalf("SaveDocumentRef(%s): %v", extra.ID, err)
				}
			}

			// Save additional AdvisorContacts (duplicate display names, absent optional fields, declared policy ref).
			for _, adv := range []planning.AdvisorContact{
				{
					ID:         "cpa-b",
					Role:       planning.AdvisorRoleCPA,
					Name:       "Pat Lee", // duplicate display name allowed
					LinkedRefs: []planning.AssetRef{"doc:return-2025", "entity:ren"},
				},
				{
					ID:         "ins-a",
					Role:       planning.AdvisorRoleInsurance,
					Name:       "Morgan Broker",
					LinkedRefs: []planning.AssetRef{"policy:home-1", "property:home"},
				},
				{
					ID:         "cpa-a",
					Role:       planning.AdvisorRoleCPA,
					Name:       "Sam Tax",
					LinkedRefs: []planning.AssetRef{"doc:deed-a"},
				},
			} {
				if _, err := h.SaveAdvisorContact(ctx, planning.SaveAdvisorContactRequest{
					Payload:     adv,
					EffectiveAt: "2026-05-10",
				}); err != nil {
					t.Fatalf("SaveAdvisorContact(%s): %v", adv.ID, err)
				}
			}

			// Verify ascending ID order and canonical sorted LinkedRefs in ListDocumentRefs.
			allDocs, err := h.ListDocumentRefs(ctx, planning.ListDocumentRefsRequest{})
			if err != nil {
				t.Fatal(err)
			}
			gotDocIDs := make([]string, len(allDocs))
			for i, d := range allDocs {
				gotDocIDs[i] = d.Payload.ID
			}
			wantDocIDs := []string{"a-household-poa", "deed-a", "return-2025", "roof-2026"}
			if !slices.Equal(gotDocIDs, wantDocIDs) {
				t.Fatalf("ListDocumentRefs order = %v, want %v", gotDocIDs, wantDocIDs)
			}
			if !slices.Equal(allDocs[2].Payload.LinkedRefs, []planning.AssetRef{"account:ira-1", "entity:ren", "grant:rsu-1"}) {
				t.Fatalf("expected canonical sorted linkedRefs on return-2025, got %v", allDocs[2].Payload.LinkedRefs)
			}

			// Filter ListDocumentRefs by linkedRef.
			homeDocs, err := h.ListDocumentRefs(ctx, planning.ListDocumentRefsRequest{LinkedRef: "property:home"})
			if err != nil || len(homeDocs) != 2 || homeDocs[0].Payload.ID != "deed-a" || homeDocs[1].Payload.ID != "roof-2026" {
				t.Fatalf("ListDocumentRefs(property:home) = (%+v, %v)", homeDocs, err)
			}
			noneDocs, err := h.ListDocumentRefs(ctx, planning.ListDocumentRefsRequest{LinkedRef: "policy:none"})
			if err != nil || noneDocs == nil || len(noneDocs) != 0 {
				t.Fatalf("ListDocumentRefs(policy:none) = (%#v, %v)", noneDocs, err)
			}

			// Filter ListAdvisorContacts by role, linkedRef, and conjunctive role+linkedRef (exact AND).
			allAdvs, err := h.ListAdvisorContacts(ctx, planning.ListAdvisorContactsRequest{})
			if err != nil {
				t.Fatal(err)
			}
			gotAdvIDs := make([]string, len(allAdvs))
			for i, a := range allAdvs {
				gotAdvIDs[i] = a.Payload.ID
			}
			wantAdvIDs := []string{"cpa-a", "cpa-b", "ins-a", "pat"}
			if !slices.Equal(gotAdvIDs, wantAdvIDs) {
				t.Fatalf("ListAdvisorContacts order = %v, want %v", gotAdvIDs, wantAdvIDs)
			}
			cpaAdvs, err := h.ListAdvisorContacts(ctx, planning.ListAdvisorContactsRequest{Role: planning.AdvisorRoleCPA})
			if err != nil || len(cpaAdvs) != 2 || cpaAdvs[0].Payload.ID != "cpa-a" || cpaAdvs[1].Payload.ID != "cpa-b" {
				t.Fatalf("ListAdvisorContacts(role=cpa) = (%+v, %v)", cpaAdvs, err)
			}
			deedAdvs, err := h.ListAdvisorContacts(ctx, planning.ListAdvisorContactsRequest{LinkedRef: "doc:deed-a"})
			if err != nil || len(deedAdvs) != 2 || deedAdvs[0].Payload.ID != "cpa-a" || deedAdvs[1].Payload.ID != "pat" {
				t.Fatalf("ListAdvisorContacts(linkedRef=doc:deed-a) = (%+v, %v)", deedAdvs, err)
			}
			exactAndAdvs, err := h.ListAdvisorContacts(ctx, planning.ListAdvisorContactsRequest{
				Role:      planning.AdvisorRoleEstateAttorney,
				LinkedRef: "doc:deed-a",
			})
			if err != nil || len(exactAndAdvs) != 1 || exactAndAdvs[0].Payload.ID != "pat" {
				t.Fatalf("ListAdvisorContacts(role=estate_attorney AND linkedRef=doc:deed-a) = (%+v, %v)", exactAndAdvs, err)
			}
			missAndAdvs, err := h.ListAdvisorContacts(ctx, planning.ListAdvisorContactsRequest{
				Role:      planning.AdvisorRoleInsurance,
				LinkedRef: "doc:deed-a",
			})
			if err != nil || missAndAdvs == nil || len(missAndAdvs) != 0 {
				t.Fatalf("ListAdvisorContacts(role=insurance AND linkedRef=doc:deed-a) = (%#v, %v)", missAndAdvs, err)
			}

			// Absent optional fields on cpa-b stay absent on JSON wire.
			cpaBJSON, err := json.Marshal(cpaAdvs[1].Payload)
			if err != nil {
				t.Fatal(err)
			}
			for _, omitted := range []string{`"firm"`, `"email"`, `"phone"`, `"notes"`} {
				if strings.Contains(string(cpaBJSON), omitted) {
					t.Fatalf("expected optional field %s to be omitted from %s", omitted, string(cpaBJSON))
				}
			}

			// Duplicate create fails with ErrAlreadyExists without appending revisions.
			if _, err := h.SaveDocumentRef(ctx, planning.SaveDocumentRefRequest{
				Payload:     deed,
				EffectiveAt: "2026-05-02",
			}); !errors.Is(err, planning.ErrAlreadyExists) {
				t.Fatalf("duplicate doc create err = %v, want ErrAlreadyExists", err)
			}
			if n := countCollectionRows(t, st, "v1/documentrefrev", "deed-a"); n != 1 {
				t.Fatalf("duplicate doc create appended revisions: count=%d, want 1", n)
			}
			if _, err := h.SaveAdvisorContact(ctx, planning.SaveAdvisorContactRequest{
				Payload:     pat,
				EffectiveAt: "2026-05-02",
			}); !errors.Is(err, planning.ErrAlreadyExists) {
				t.Fatalf("duplicate advisor create err = %v, want ErrAlreadyExists", err)
			}
			if n := countCollectionRows(t, st, "v1/advisorcontactrev", "pat"); n != 1 {
				t.Fatalf("duplicate advisor create appended revisions: count=%d, want 1", n)
			}

			// Guarded no-op returns exact current envelope without appending noise or altering HouseholdState.
			stateBeforeNoop, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			noopDoc, err := h.SaveDocumentRef(ctx, planning.SaveDocumentRefRequest{
				Payload:          deed,
				EffectiveAt:      "2026-05-01",
				ExpectedRevision: "1",
				ActorEntityID:    "entity:ren",
				SourceDocID:      "doc:intake-2026",
				ProposalID:       "prop-doc-1",
			})
			if err != nil || !reflect.DeepEqual(noopDoc, docRev1) {
				t.Fatalf("guarded doc no-op = (%+v, %v), want exact %+v", noopDoc, err, docRev1)
			}
			if n := countCollectionRows(t, st, "v1/documentrefrev", "deed-a"); n != 1 {
				t.Fatalf("guarded doc no-op appended revision: count=%d, want 1", n)
			}

			// Guarded no-op on unsorted linkedRefs that canonicalize identically also appends zero revisions.
			roofCur, err := h.GetDocumentRef(ctx, planning.GetDocumentRefRequest{ID: "roof-2026"})
			if err != nil {
				t.Fatal(err)
			}
			roofUnsorted := roofCur.Payload
			roofUnsorted.LinkedRefs = []planning.AssetRef{"property:home", "other:contractor-warranty"}
			noopRoof, err := h.SaveDocumentRef(ctx, planning.SaveDocumentRefRequest{
				Payload:          roofUnsorted,
				EffectiveAt:      roofCur.EffectiveAt,
				ExpectedRevision: roofCur.Revision,
			})
			if err != nil || !reflect.DeepEqual(noopRoof, roofCur) {
				t.Fatalf("unsorted linkedRefs guarded no-op = (%+v, %v), want %+v", noopRoof, err, roofCur)
			}
			if n := countCollectionRows(t, st, "v1/documentrefrev", "roof-2026"); n != 1 {
				t.Fatalf("unsorted linkedRefs guarded no-op appended revision: count=%d", n)
			}

			noopPat, err := h.SaveAdvisorContact(ctx, planning.SaveAdvisorContactRequest{
				Payload:          pat,
				EffectiveAt:      "2026-05-01",
				ExpectedRevision: "1",
				ActorEntityID:    "entity:ren",
				SourceDocID:      "doc:deed-a",
				ProposalID:       "prop-adv-1",
			})
			if err != nil || !reflect.DeepEqual(noopPat, patRev1) {
				t.Fatalf("guarded advisor no-op = (%+v, %v), want exact %+v", noopPat, err, patRev1)
			}
			if n := countCollectionRows(t, st, "v1/advisorcontactrev", "pat"); n != 1 {
				t.Fatalf("guarded advisor no-op appended revision: count=%d, want 1", n)
			}
			stateAfterNoop, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if stateAfterNoop.Digest != stateBeforeNoop.Digest {
				t.Fatalf("guarded no-ops changed HouseholdState digest")
			}

			// ArchiveDocumentRef & ArchiveAdvisorContact: stale rev fails, current rev tombstones & reserves ID.
			if _, err := h.ArchiveDocumentRef(ctx, planning.ArchiveDocumentRefRequest{
				ID:               "a-household-poa",
				EffectiveAt:      "2026-06-01",
				ExpectedRevision: "9",
			}); !errors.Is(err, planning.ErrRevisionConflict) {
				t.Fatalf("stale ArchiveDocumentRef err = %v, want ErrRevisionConflict", err)
			}
			if n := countCollectionRows(t, st, "v1/documentrefrev", "a-household-poa"); n != 1 {
				t.Fatalf("stale ArchiveDocumentRef appended revision: count=%d", n)
			}

			archDoc, err := h.ArchiveDocumentRef(ctx, planning.ArchiveDocumentRefRequest{
				ID:               "a-household-poa",
				EffectiveAt:      "2026-06-01",
				ExpectedRevision: "1",
				ActorEntityID:    "entity:ren",
			})
			if err != nil || archDoc.Revision != "2" || archDoc.Status != planning.EnvelopeStatusTombstoned ||
				archDoc.Payload.ID != "a-household-poa" {
				t.Fatalf("ArchiveDocumentRef = (%+v, %v)", archDoc, err)
			}
			if _, err := h.GetDocumentRef(ctx, planning.GetDocumentRefRequest{ID: "a-household-poa"}); !errors.Is(err, planning.ErrNotFound) {
				t.Fatalf("GetDocumentRef after archive err = %v, want ErrNotFound", err)
			}
			if _, err := h.SaveDocumentRef(ctx, planning.SaveDocumentRefRequest{
				Payload:     archDoc.Payload,
				EffectiveAt: "2026-06-02",
			}); !errors.Is(err, planning.ErrAlreadyExists) {
				t.Fatalf("re-create archived doc err = %v, want ErrAlreadyExists", err)
			}
			if _, err := h.SaveDocumentRef(ctx, planning.SaveDocumentRefRequest{
				Payload:          archDoc.Payload,
				EffectiveAt:      "2026-06-02",
				ExpectedRevision: "2",
			}); !errors.Is(err, planning.ErrNotFound) {
				t.Fatalf("replace archived doc err = %v, want ErrNotFound", err)
			}
			if _, err := h.ArchiveDocumentRef(ctx, planning.ArchiveDocumentRefRequest{
				ID:               "a-household-poa",
				EffectiveAt:      "2026-06-02",
				ExpectedRevision: "2",
			}); !errors.Is(err, planning.ErrNotFound) {
				t.Fatalf("double ArchiveDocumentRef err = %v, want ErrNotFound", err)
			}
			if n := countCollectionRows(t, st, "v1/documentrefrev", "a-household-poa"); n != 2 {
				t.Fatalf("archived doc revision count = %d, want 2", n)
			}

			// ArchiveAdvisorContact follows the exact same tombstone & ID reservation lifecycle.
			if _, err := h.ArchiveAdvisorContact(ctx, planning.ArchiveAdvisorContactRequest{
				ID:               "cpa-a",
				EffectiveAt:      "2026-06-01",
				ExpectedRevision: "9",
			}); !errors.Is(err, planning.ErrRevisionConflict) {
				t.Fatalf("stale ArchiveAdvisorContact err = %v, want ErrRevisionConflict", err)
			}
			archAdv, err := h.ArchiveAdvisorContact(ctx, planning.ArchiveAdvisorContactRequest{
				ID:               "cpa-a",
				EffectiveAt:      "2026-06-01",
				ExpectedRevision: "1",
				ActorEntityID:    "entity:ren",
			})
			if err != nil || archAdv.Revision != "2" || archAdv.Status != planning.EnvelopeStatusTombstoned ||
				archAdv.Payload.ID != "cpa-a" {
				t.Fatalf("ArchiveAdvisorContact = (%+v, %v)", archAdv, err)
			}
			if _, err := h.GetAdvisorContact(ctx, planning.GetAdvisorContactRequest{ID: "cpa-a"}); !errors.Is(err, planning.ErrNotFound) {
				t.Fatalf("GetAdvisorContact after archive err = %v, want ErrNotFound", err)
			}
			if _, err := h.SaveAdvisorContact(ctx, planning.SaveAdvisorContactRequest{
				Payload:     archAdv.Payload,
				EffectiveAt: "2026-06-02",
			}); !errors.Is(err, planning.ErrAlreadyExists) {
				t.Fatalf("re-create archived advisor err = %v, want ErrAlreadyExists", err)
			}
			if _, err := h.SaveAdvisorContact(ctx, planning.SaveAdvisorContactRequest{
				Payload:          archAdv.Payload,
				EffectiveAt:      "2026-06-02",
				ExpectedRevision: "2",
			}); !errors.Is(err, planning.ErrNotFound) {
				t.Fatalf("replace archived advisor err = %v, want ErrNotFound", err)
			}
			if n := countCollectionRows(t, st, "v1/advisorcontactrev", "cpa-a"); n != 2 {
				t.Fatalf("archived advisor revision count = %d, want 2", n)
			}

			// Verify bi-temporal ReadAsOf works on both document and advisor revision logs.
			if err := st.View(ctx, func(r household.Reader) error {
				rev1, err := planning.ReadAsOf[planning.DocumentRef](r, "v1/documentrefrev", []string{"a-household-poa"}, planning.AsOfQuery{EffectiveDate: "2026-05-15"}, 1, nil)
				if err != nil || rev1.Revision != "1" || rev1.Status != planning.EnvelopeStatusActive {
					t.Fatalf("ReadAsOf active doc = (%+v, %v)", rev1, err)
				}
				tomb, err := planning.ReadAsOf[planning.DocumentRef](r, "v1/documentrefrev", []string{"a-household-poa"}, planning.AsOfQuery{EffectiveDate: "2026-06-01", IncludeTombstoned: true}, 1, nil)
				if err != nil || tomb.Revision != "2" || tomb.Status != planning.EnvelopeStatusTombstoned {
					t.Fatalf("ReadAsOf tombstoned doc = (%+v, %v)", tomb, err)
				}
				tombAdv, err := planning.ReadAsOf[planning.AdvisorContact](r, "v1/advisorcontactrev", []string{"cpa-a"}, planning.AsOfQuery{EffectiveDate: "2026-06-01", IncludeTombstoned: true}, 1, nil)
				if err != nil || tombAdv.Revision != "2" || tombAdv.Status != planning.EnvelopeStatusTombstoned {
					t.Fatalf("ReadAsOf tombstoned advisor = (%+v, %v)", tombAdv, err)
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}

			// Store passes VerifyReader with zero issues.
			if err := st.View(ctx, func(r household.Reader) error {
				_, issues, err := storage.VerifyReader(r, storage.Version)
				if err != nil {
					return err
				}
				if len(issues) != 0 {
					t.Fatalf("VerifyReader issues = %+v, want empty", issues)
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestDocumentRefAttestationResetAndLinkResolution(t *testing.T) {
	ctx := t.Context()
	h, st := openDocumentTestHousehold(t, "memory")
	seedDocumentNativeTargets(t, h)

	base := planning.DocumentRef{
		ID:            "deed-a",
		Kind:          planning.DocumentKindDeed,
		Title:         "Demo home deed",
		URI:           "file:///demo/home-deed.pdf",
		SHA256:        testDocSHA1,
		EffectiveDate: "2026-05-01",
		VerifiedAt:    "2026-05-02T12:00:00Z",
		LinkedRefs:    []planning.AssetRef{"property:home"},
	}
	rev1, err := h.SaveDocumentRef(ctx, planning.SaveDocumentRefRequest{
		Payload:     base,
		EffectiveAt: "2026-05-01",
	})
	if err != nil || rev1.Payload.VerifiedAt != "2026-05-02T12:00:00Z" {
		t.Fatalf("create rev1 = (%+v, %v)", rev1, err)
	}

	// 1. Metadata-only edit (URI and SHA-256 unchanged) preserves prior verifiedAt.
	metaEdit := rev1.Payload
	metaEdit.Title = "Demo home deed (annotated)"
	rev2, err := h.SaveDocumentRef(ctx, planning.SaveDocumentRefRequest{
		Payload:          metaEdit,
		EffectiveAt:      "2026-05-03",
		ExpectedRevision: rev1.Revision,
	})
	if err != nil || rev2.Revision != "2" || rev2.Payload.VerifiedAt != "2026-05-02T12:00:00Z" {
		t.Fatalf("metadata-only edit rev2 = (%+v, %v)", rev2, err)
	}

	// 2. Replacing URI while carrying over the old verifiedAt clears prior attestation.
	uriCarry := rev2.Payload
	uriCarry.URI = "file:///demo/home-deed-v2.pdf"
	// Equivalent subsecond formatting of the same instant must also be treated as stale carryover.
	uriCarry.VerifiedAt = "2026-05-02T12:00:00.000Z"
	rev3, err := h.SaveDocumentRef(ctx, planning.SaveDocumentRefRequest{
		Payload:          uriCarry,
		EffectiveAt:      "2026-05-04",
		ExpectedRevision: rev2.Revision,
	})
	if err != nil || rev3.Revision != "3" || rev3.Payload.VerifiedAt != "" {
		t.Fatalf("URI change with stale verifiedAt must clear attestation: (%+v, %v)", rev3, err)
	}

	// 3. Supplying a fresh explicit verifiedAt with a SHA-256 update preserves the fresh attestation.
	shaFresh := rev3.Payload
	shaFresh.SHA256 = testDocSHA2
	shaFresh.VerifiedAt = "2026-05-05T15:30:00Z"
	rev4, err := h.SaveDocumentRef(ctx, planning.SaveDocumentRefRequest{
		Payload:          shaFresh,
		EffectiveAt:      "2026-05-05",
		ExpectedRevision: rev3.Revision,
	})
	if err != nil || rev4.Revision != "4" || rev4.Payload.VerifiedAt != "2026-05-05T15:30:00Z" {
		t.Fatalf("SHA-256 update with fresh verifiedAt rev4 = (%+v, %v)", rev4, err)
	}

	// 4. Replacing SHA-256 while carrying over exact rev4 verifiedAt clears prior attestation.
	shaCarry := rev4.Payload
	shaCarry.SHA256 = testDocSHA3
	rev5, err := h.SaveDocumentRef(ctx, planning.SaveDocumentRefRequest{
		Payload:          shaCarry,
		EffectiveAt:      "2026-05-06",
		ExpectedRevision: rev4.Revision,
	})
	if err != nil || rev5.Revision != "5" || rev5.Payload.VerifiedAt != "" {
		t.Fatalf("SHA-256 change with carried-over verifiedAt must clear attestation: (%+v, %v)", rev5, err)
	}

	// 5. Replacing URI while omitting verifiedAt leaves it absent.
	reverified := rev5.Payload
	reverified.VerifiedAt = "2026-05-07T08:00:00Z"
	rev6, err := h.SaveDocumentRef(ctx, planning.SaveDocumentRefRequest{
		Payload:          reverified,
		EffectiveAt:      "2026-05-07",
		ExpectedRevision: rev5.Revision,
	})
	if err != nil || rev6.Payload.VerifiedAt != "2026-05-07T08:00:00Z" {
		t.Fatalf("reverify rev6 = (%+v, %v)", rev6, err)
	}
	uriOmit := rev6.Payload
	uriOmit.URI = "file:///demo/home-deed-v3.pdf"
	uriOmit.VerifiedAt = ""
	rev7, err := h.SaveDocumentRef(ctx, planning.SaveDocumentRefRequest{
		Payload:          uriOmit,
		EffectiveAt:      "2026-05-08",
		ExpectedRevision: rev6.Revision,
	})
	if err != nil || rev7.Revision != "7" || rev7.Payload.VerifiedAt != "" {
		t.Fatalf("URI change omitting verifiedAt rev7 = (%+v, %v)", rev7, err)
	}

	// 6. Link resolution rejects missing/archived native targets, missing doc:, and self-link with exact JSON Pointers.
	for _, tc := range []struct {
		name    string
		refs    []planning.AssetRef
		wantPtr string
	}{
		{"missing account", []planning.AssetRef{"account:no-such"}, "/payload/linkedRefs/0"},
		{"missing property at index 1", []planning.AssetRef{"policy:umbrella", "property:no-such"}, "/payload/linkedRefs/1"},
		{"missing grant", []planning.AssetRef{"grant:no-such"}, "/payload/linkedRefs/0"},
		{"missing entity", []planning.AssetRef{"entity:no-such"}, "/payload/linkedRefs/0"},
		{"missing doc", []planning.AssetRef{"doc:no-such"}, "/payload/linkedRefs/0"},
		{"self doc link", []planning.AssetRef{"doc:link-check"}, "/payload/linkedRefs/0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := h.SaveDocumentRef(ctx, planning.SaveDocumentRefRequest{
				Payload: planning.DocumentRef{
					ID:            "link-check",
					Kind:          planning.DocumentKindStatement,
					Title:         "Link check",
					URI:           "file:///demo/check.pdf",
					SHA256:        testDocSHA1,
					EffectiveDate: "2026-05-01",
					LinkedRefs:    tc.refs,
				},
				EffectiveAt: "2026-05-01",
			})
			if !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("expected ErrInvalidInput, got %v", err)
			}
			if ptr, _ := contractjson.Pointer(err); ptr != tc.wantPtr {
				t.Fatalf("pointer = %q, want %q (err=%v)", ptr, tc.wantPtr, err)
			}
		})
	}

	// 6b. Active cross-document doc:<id> link resolves on DocumentRef creation too.
	if _, err := h.SaveDocumentRef(ctx, planning.SaveDocumentRefRequest{
		Payload: planning.DocumentRef{
			ID:            "deed-addendum",
			Kind:          planning.DocumentKindDeed,
			Title:         "Deed addendum",
			URI:           "file:///demo/home-deed-addendum.pdf",
			SHA256:        testDocSHA2,
			EffectiveDate: "2026-05-08",
			LinkedRefs:    []planning.AssetRef{"doc:deed-a", "property:home"},
		},
		EffectiveAt: "2026-05-08",
	}); err != nil {
		t.Fatalf("SaveDocumentRef(deed-addendum -> doc:deed-a): %v", err)
	}

	// 7. Historical links to archived records remain valid on existing/superseded rows,
	// while new links to already-archived targets are rejected.
	patRev1, err := h.SaveAdvisorContact(ctx, planning.SaveAdvisorContactRequest{
		Payload: planning.AdvisorContact{
			ID:         "pat",
			Role:       planning.AdvisorRoleEstateAttorney,
			Name:       "Pat Lee",
			LinkedRefs: []planning.AssetRef{"doc:deed-a", "property:home"},
		},
		EffectiveAt: "2026-05-08",
	})
	if err != nil {
		t.Fatalf("SaveAdvisorContact(pat): %v", err)
	}

	// Archive property:home and doc:deed-a.
	propRec, err := h.GetRealEstateProperty(ctx, "home")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.ArchiveRealEstateProperty(ctx, "home", propRec.Revision); err != nil {
		t.Fatalf("ArchiveRealEstateProperty(home): %v", err)
	}
	if _, err := h.ArchiveDocumentRef(ctx, planning.ArchiveDocumentRefRequest{
		ID:               "deed-a",
		EffectiveAt:      "2026-05-09",
		ExpectedRevision: rev7.Revision,
	}); err != nil {
		t.Fatalf("ArchiveDocumentRef(deed-a): %v", err)
	}

	// Updating pat's phone while retaining historical links to archived doc:deed-a & property:home MUST succeed.
	patEdit := patRev1.Payload
	patEdit.Phone = "555-0199"
	patRev2, err := h.SaveAdvisorContact(ctx, planning.SaveAdvisorContactRequest{
		Payload:          patEdit,
		EffectiveAt:      "2026-05-10",
		ExpectedRevision: patRev1.Revision,
	})
	if err != nil || patRev2.Revision != "2" || !slices.Equal(patRev2.Payload.LinkedRefs, []planning.AssetRef{"doc:deed-a", "property:home"}) {
		t.Fatalf("updating pat retaining historical links failed: (%+v, %v)", patRev2, err)
	}

	// Creating a NEW advisor linking to archived doc:deed-a or archived property:home MUST fail.
	// Also archive ira-1, rsu-1, and ren to confirm every native target kind rejects new links once archived.
	acctRec, err := h.InvestmentAccount(ctx, "ira-1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.ArchiveInvestmentAccount(ctx, "ira-1", acctRec.Revision); err != nil {
		t.Fatalf("ArchiveInvestmentAccount(ira-1): %v", err)
	}
	grantRec, err := h.GetEquityGrant(ctx, "rsu-1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.ArchiveEquityGrant(ctx, "rsu-1", grantRec.Revision); err != nil {
		t.Fatalf("ArchiveEquityGrant(rsu-1): %v", err)
	}
	renRec, err := h.GetHouseholdEntity(ctx, "ren")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.ArchiveHouseholdEntity(ctx, planning.ArchiveHouseholdEntityRequest{
		ID:               "ren",
		EffectiveAt:      "2026-05-09",
		ExpectedRevision: renRec.Revision,
	}); err != nil {
		t.Fatalf("ArchiveHouseholdEntity(ren): %v", err)
	}

	for _, archivedRef := range []planning.AssetRef{"doc:deed-a", "property:home", "account:ira-1", "grant:rsu-1", "entity:ren"} {
		if _, err := h.SaveAdvisorContact(ctx, planning.SaveAdvisorContactRequest{
			Payload: planning.AdvisorContact{
				ID:         "new-adv",
				Role:       planning.AdvisorRoleAdvisor,
				Name:       "New Advisor",
				LinkedRefs: []planning.AssetRef{archivedRef},
			},
			EffectiveAt: "2026-05-10",
		}); !errors.Is(err, planning.ErrInvalidInput) {
			t.Fatalf("expected ErrInvalidInput for new link to archived %s, got %v", archivedRef, err)
		} else if ptr, _ := contractjson.Pointer(err); ptr != "/payload/linkedRefs/0" {
			t.Fatalf("pointer for archived %s = %q, want /payload/linkedRefs/0", archivedRef, ptr)
		}
	}

	// Escaped DocumentRef IDs round-trip losslessly via canonical AssetRef doc:<encoded-id>.
	escapedDoc := planning.DocumentRef{
		ID:            "deed:2026 v1",
		Kind:          planning.DocumentKindDeed,
		Title:         "Escaped ID deed",
		URI:           "file:///demo/escaped-deed.pdf",
		SHA256:        testDocSHA1,
		EffectiveDate: "2026-05-10",
		LinkedRefs:    []planning.AssetRef{"policy:umbrella"},
	}
	if _, err := h.SaveDocumentRef(ctx, planning.SaveDocumentRefRequest{
		Payload:     escapedDoc,
		EffectiveAt: "2026-05-10",
	}); err != nil {
		t.Fatalf("SaveDocumentRef(escaped): %v", err)
	}
	escapedRef, err := escapedDoc.Ref()
	if err != nil || escapedRef != "doc:deed%3A2026%20v1" {
		t.Fatalf("escapedDoc.Ref() = (%q, %v)", escapedRef, err)
	}
	if _, err := h.SaveAdvisorContact(ctx, planning.SaveAdvisorContactRequest{
		Payload: planning.AdvisorContact{
			ID:         "escaped-adv",
			Role:       planning.AdvisorRoleAdvisor,
			Name:       "Escaped Link Advisor",
			LinkedRefs: []planning.AssetRef{escapedRef},
		},
		EffectiveAt: "2026-05-10",
	}); err != nil {
		t.Fatalf("SaveAdvisorContact(escaped doc ref): %v", err)
	}

	// Store still passes VerifyReader cleanly with historical links to archived records.
	if err := st.View(ctx, func(r household.Reader) error {
		_, issues, err := storage.VerifyReader(r, storage.Version)
		if err != nil {
			return err
		}
		if len(issues) != 0 {
			t.Fatalf("VerifyReader issues with historical links: %+v", issues)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestDocumentAndAdvisorContactConcurrentRevisionConflict(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			h, st := openDocumentTestHousehold(t, backend)
			seedDocumentNativeTargets(t, h)

			docRev1, err := h.SaveDocumentRef(ctx, planning.SaveDocumentRefRequest{
				Payload: planning.DocumentRef{
					ID:            "deed-a",
					Kind:          planning.DocumentKindDeed,
					Title:         "Demo home deed",
					URI:           "file:///demo/home-deed.pdf",
					SHA256:        testDocSHA1,
					EffectiveDate: "2026-05-01",
					LinkedRefs:    []planning.AssetRef{"property:home"},
				},
				EffectiveAt: "2026-05-01",
			})
			if err != nil || docRev1.Revision != "1" {
				t.Fatalf("seed deed-a: (%+v, %v)", docRev1, err)
			}
			patRev1, err := h.SaveAdvisorContact(ctx, planning.SaveAdvisorContactRequest{
				Payload: planning.AdvisorContact{
					ID:         "pat",
					Role:       planning.AdvisorRoleEstateAttorney,
					Name:       "Pat Lee",
					LinkedRefs: []planning.AssetRef{"doc:deed-a"},
				},
				EffectiveAt: "2026-05-01",
			})
			if err != nil || patRev1.Revision != "1" {
				t.Fatalf("seed pat: (%+v, %v)", patRev1, err)
			}

			const contenders = 4

			// Competing DocumentRef updates against revision "1".
			docStart := make(chan struct{})
			docErrs := make([]error, contenders)
			docEnvs := make([]planning.VersionedEnvelope[planning.DocumentRef], contenders)
			var wg sync.WaitGroup
			for i := 0; i < contenders; i++ {
				wg.Add(1)
				go func(idx int) {
					defer wg.Done()
					<-docStart
					p := docRev1.Payload
					p.Title = "Demo home deed contender " + string(rune('A'+idx))
					docEnvs[idx], docErrs[idx] = h.SaveDocumentRef(ctx, planning.SaveDocumentRefRequest{
						Payload:          p,
						EffectiveAt:      "2026-05-02",
						ExpectedRevision: "1",
					})
				}(i)
			}
			close(docStart)
			wg.Wait()

			docWins, docConflicts := 0, 0
			for i, e := range docErrs {
				switch {
				case e == nil:
					docWins++
					if docEnvs[i].Revision != "2" {
						t.Fatalf("winner doc revision = %q, want 2", docEnvs[i].Revision)
					}
				case errors.Is(e, planning.ErrRevisionConflict):
					docConflicts++
				default:
					t.Fatalf("unexpected doc contender error: %v", e)
				}
			}
			if docWins != 1 || docConflicts != contenders-1 {
				t.Fatalf("doc contenders wins=%d conflicts=%d, want 1 and %d", docWins, docConflicts, contenders-1)
			}
			if n := countCollectionRows(t, st, "v1/documentrefrev", "deed-a"); n != 2 {
				t.Fatalf("doc revision rows = %d, want 2 (zero revisions appended by losers)", n)
			}

			// Competing AdvisorContact updates against revision "1".
			advStart := make(chan struct{})
			advErrs := make([]error, contenders)
			advEnvs := make([]planning.VersionedEnvelope[planning.AdvisorContact], contenders)
			for i := 0; i < contenders; i++ {
				wg.Add(1)
				go func(idx int) {
					defer wg.Done()
					<-advStart
					p := patRev1.Payload
					p.Firm = "Firm " + string(rune('A'+idx))
					advEnvs[idx], advErrs[idx] = h.SaveAdvisorContact(ctx, planning.SaveAdvisorContactRequest{
						Payload:          p,
						EffectiveAt:      "2026-05-02",
						ExpectedRevision: "1",
					})
				}(i)
			}
			close(advStart)
			wg.Wait()

			advWins, advConflicts := 0, 0
			for i, e := range advErrs {
				switch {
				case e == nil:
					advWins++
					if advEnvs[i].Revision != "2" {
						t.Fatalf("winner advisor revision = %q, want 2", advEnvs[i].Revision)
					}
				case errors.Is(e, planning.ErrRevisionConflict):
					advConflicts++
				default:
					t.Fatalf("unexpected advisor contender error: %v", e)
				}
			}
			if advWins != 1 || advConflicts != contenders-1 {
				t.Fatalf("advisor contenders wins=%d conflicts=%d, want 1 and %d", advWins, advConflicts, contenders-1)
			}
			if n := countCollectionRows(t, st, "v1/advisorcontactrev", "pat"); n != 2 {
				t.Fatalf("advisor revision rows = %d, want 2 (zero revisions appended by losers)", n)
			}
		})
	}
}

func TestDocumentAndAdvisorContactValidationAndFutureSchemaFailClosed(t *testing.T) {
	ctx := t.Context()
	h, st := openDocumentTestHousehold(t, "memory")

	// Invalid input requests return ErrInvalidInput with RFC 6901 JSON Pointers.
	if _, err := h.SaveDocumentRef(ctx, planning.SaveDocumentRefRequest{
		Payload: planning.DocumentRef{
			ID:            "bad-uri",
			Kind:          planning.DocumentKindDeed,
			Title:         "Bad",
			URI:           "https://example.invalid/deed.pdf",
			SHA256:        testDocSHA1,
			EffectiveDate: "2026-05-01",
			LinkedRefs:    []planning.AssetRef{},
		},
		EffectiveAt: "2026-05-01",
	}); !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for https URI, got %v", err)
	} else if ptr, _ := contractjson.Pointer(err); ptr != "/payload/uri" {
		t.Fatalf("pointer = %q, want /payload/uri", ptr)
	}

	if _, err := h.SaveDocumentRef(ctx, planning.SaveDocumentRefRequest{
		Payload: planning.DocumentRef{
			ID:            "bad-rev",
			Kind:          planning.DocumentKindDeed,
			Title:         "Bad Rev",
			URI:           "file:///demo/deed.pdf",
			SHA256:        testDocSHA1,
			EffectiveDate: "2026-05-01",
			LinkedRefs:    []planning.AssetRef{},
		},
		EffectiveAt:      "2026-05-01",
		ExpectedRevision: "0",
	}); !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for revision 0, got %v", err)
	} else if ptr, _ := contractjson.Pointer(err); ptr != "/expectedRevision" {
		t.Fatalf("pointer = %q, want /expectedRevision", ptr)
	}

	if _, err := h.GetDocumentRef(ctx, planning.GetDocumentRefRequest{ID: ""}); !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for empty GetDocumentRef ID, got %v", err)
	} else if ptr, _ := contractjson.Pointer(err); ptr != "/id" {
		t.Fatalf("pointer = %q, want /id", ptr)
	}

	if _, err := h.ListDocumentRefs(ctx, planning.ListDocumentRefsRequest{LinkedRef: "bad-ref"}); !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for invalid ListDocumentRefs linkedRef, got %v", err)
	} else if ptr, _ := contractjson.Pointer(err); ptr != "/linkedRef" {
		t.Fatalf("pointer = %q, want /linkedRef", ptr)
	}

	if _, err := h.ListAdvisorContacts(ctx, planning.ListAdvisorContactsRequest{Role: "lawyer"}); !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for invalid ListAdvisorContacts role, got %v", err)
	} else if ptr, _ := contractjson.Pointer(err); ptr != "/role" {
		t.Fatalf("pointer = %q, want /role", ptr)
	}

	if _, err := h.ArchiveAdvisorContact(ctx, planning.ArchiveAdvisorContactRequest{
		ID:               "pat",
		EffectiveAt:      "2026-05-01",
		ExpectedRevision: "",
	}); !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for empty ArchiveAdvisorContact expectedRevision, got %v", err)
	} else if ptr, _ := contractjson.Pointer(err); ptr != "/expectedRevision" {
		t.Fatalf("pointer = %q, want /expectedRevision", ptr)
	}

	// Inject future schemaVersion=99 rows and verify fail-closed ErrUnsupportedSchemaVersion.
	if err := st.Update(ctx, func(w household.Writer) error {
		docRow, err := json.Marshal(storage.RevisionRecord{
			Revision: 1,
			Envelope: `{"schemaVersion":99,"revision":"1","status":"active","effectiveAt":"2026-05-01","recordedAt":"2026-05-01T12:00:00Z","payload":{"id":"future-doc"}}`,
		})
		if err != nil {
			return err
		}
		if err := w.Put(storage.K("documentref", "future-doc"), docRow); err != nil {
			return err
		}
		advRow, err := json.Marshal(storage.RevisionRecord{
			Revision: 1,
			Envelope: `{"schemaVersion":99,"revision":"1","status":"active","effectiveAt":"2026-05-01","recordedAt":"2026-05-01T12:00:00Z","payload":{"id":"future-adv"}}`,
		})
		if err != nil {
			return err
		}
		return w.Put(storage.K("advisorcontact", "future-adv"), advRow)
	}); err != nil {
		t.Fatal(err)
	}

	if _, err := h.GetDocumentRef(ctx, planning.GetDocumentRefRequest{ID: "future-doc"}); !errors.Is(err, planning.ErrUnsupportedSchemaVersion) {
		t.Fatalf("GetDocumentRef(v99) err = %v, want ErrUnsupportedSchemaVersion", err)
	}
	if _, err := h.ListDocumentRefs(ctx, planning.ListDocumentRefsRequest{}); !errors.Is(err, planning.ErrUnsupportedSchemaVersion) {
		t.Fatalf("ListDocumentRefs(v99) err = %v, want ErrUnsupportedSchemaVersion", err)
	}
	if _, err := h.GetAdvisorContact(ctx, planning.GetAdvisorContactRequest{ID: "future-adv"}); !errors.Is(err, planning.ErrUnsupportedSchemaVersion) {
		t.Fatalf("GetAdvisorContact(v99) err = %v, want ErrUnsupportedSchemaVersion", err)
	}
	if _, err := h.ListAdvisorContacts(ctx, planning.ListAdvisorContactsRequest{}); !errors.Is(err, planning.ErrUnsupportedSchemaVersion) {
		t.Fatalf("ListAdvisorContacts(v99) err = %v, want ErrUnsupportedSchemaVersion", err)
	}
	if _, err := h.ArchiveDocumentRef(ctx, planning.ArchiveDocumentRefRequest{
		ID:               "future-doc",
		EffectiveAt:      "2026-05-02",
		ExpectedRevision: "1",
	}); !errors.Is(err, planning.ErrUnsupportedSchemaVersion) {
		t.Fatalf("ArchiveDocumentRef(v99) err = %v, want ErrUnsupportedSchemaVersion", err)
	}
	if _, err := h.ArchiveAdvisorContact(ctx, planning.ArchiveAdvisorContactRequest{
		ID:               "future-adv",
		EffectiveAt:      "2026-05-02",
		ExpectedRevision: "1",
	}); !errors.Is(err, planning.ErrUnsupportedSchemaVersion) {
		t.Fatalf("ArchiveAdvisorContact(v99) err = %v, want ErrUnsupportedSchemaVersion", err)
	}
}

func TestDocumentAndAdvisorContactBudgetOpeningCashNonInterference(t *testing.T) {
	ctx := t.Context()

	cases := []struct {
		name      string
		setCash   bool
		cashCents int64
	}{
		{name: "non_round_10_07", setCash: true, cashCents: 1007},
		{name: "known_zero_0_00", setCash: true, cashCents: 0},
		{name: "unknown_omitted", setCash: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h, _ := openDocumentTestHousehold(t, "memory")
			seedDocumentNativeTargets(t, h)

			if tc.setCash {
				if _, err := h.SetOpeningCash(ctx, "2026-05-01", planning.USDFromCents(tc.cashCents), ""); err != nil {
					t.Fatalf("SetOpeningCash(%d): %v", tc.cashCents, err)
				}
			}

			before, err := h.MonthlyBudget(ctx, "2026-05")
			if err != nil {
				t.Fatalf("MonthlyBudget before: %v", err)
			}

			// Run full DocumentRef and AdvisorContact CRUD mutations.
			doc1, err := h.SaveDocumentRef(ctx, planning.SaveDocumentRefRequest{
				Payload: planning.DocumentRef{
					ID:            "deed-a",
					Kind:          planning.DocumentKindDeed,
					Title:         "Demo home deed",
					URI:           "file:///demo/home-deed.pdf",
					SHA256:        testDocSHA1,
					EffectiveDate: "2026-05-01",
					VerifiedAt:    "2026-05-02T12:00:00Z",
					LinkedRefs:    []planning.AssetRef{"property:home"},
				},
				EffectiveAt: "2026-05-01",
			})
			if err != nil {
				t.Fatal(err)
			}
			pat1, err := h.SaveAdvisorContact(ctx, planning.SaveAdvisorContactRequest{
				Payload: planning.AdvisorContact{
					ID:         "pat",
					Role:       planning.AdvisorRoleEstateAttorney,
					Name:       "Pat Lee",
					Firm:       "River Law",
					LinkedRefs: []planning.AssetRef{"doc:deed-a", "entity:ren"},
				},
				EffectiveAt: "2026-05-01",
			})
			if err != nil {
				t.Fatal(err)
			}
			doc2Payload := doc1.Payload
			doc2Payload.Title = "Demo home deed v2"
			doc2, err := h.SaveDocumentRef(ctx, planning.SaveDocumentRefRequest{
				Payload:          doc2Payload,
				EffectiveAt:      "2026-05-03",
				ExpectedRevision: doc1.Revision,
			})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := h.ArchiveAdvisorContact(ctx, planning.ArchiveAdvisorContactRequest{
				ID:               "pat",
				EffectiveAt:      "2026-05-04",
				ExpectedRevision: pat1.Revision,
			}); err != nil {
				t.Fatal(err)
			}
			if _, err := h.ArchiveDocumentRef(ctx, planning.ArchiveDocumentRefRequest{
				ID:               "deed-a",
				EffectiveAt:      "2026-05-05",
				ExpectedRevision: doc2.Revision,
			}); err != nil {
				t.Fatal(err)
			}

			after, err := h.MonthlyBudget(ctx, "2026-05")
			if err != nil {
				t.Fatalf("MonthlyBudget after: %v", err)
			}
			if !reflect.DeepEqual(after, before) {
				t.Fatalf("DocumentRef/AdvisorContact CRUD mutated BudgetMonth:\nbefore=%+v\nafter =%+v", before, after)
			}
			if tc.setCash {
				gotOpen, ok := after.Opening.Value()
				if !ok || gotOpen.Cents() != tc.cashCents {
					t.Fatalf("opening cash = (%s, %v), want %d cents", gotOpen, ok, tc.cashCents)
				}
			} else if _, ok := after.Opening.Value(); ok {
				t.Fatalf("expected unknown/omitted opening cash to remain unknown, got %+v", after.Opening)
			}
		})
	}
}

func TestDocumentRefTaxYearExpansionAndFiltering(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			h, st := openDocumentTestHousehold(t, backend)
			seedDocumentNativeTargets(t, h)

			docs := []planning.DocumentRef{
				{
					ID:            "k1-2026",
					Kind:          planning.DocumentKindK1,
					Title:         "2026 Partnership K-1",
					URI:           "file:///demo/tax/k1-2026.pdf",
					SHA256:        testDocSHA1,
					EffectiveDate: "2026-03-15",
					TaxYear:       2026,
					LinkedRefs:    []planning.AssetRef{"entity:ren"},
				},
				{
					ID:            "form-1099-2026",
					Kind:          planning.DocumentKind1099,
					Title:         "2026 Brokerage 1099-DIV",
					URI:           "file:///demo/tax/1099-2026.pdf",
					SHA256:        testDocSHA2,
					EffectiveDate: "2026-02-15",
					TaxYear:       2026,
					LinkedRefs:    []planning.AssetRef{"account:ira-1"},
				},
				{
					ID:            "est-q1-2026",
					Kind:          planning.DocumentKindEstimatedTaxReceipt,
					Title:         "2026 Q1 EFTPS Receipt",
					URI:           "file:///demo/tax/eftps-q1-2026.pdf",
					SHA256:        testDocSHA3,
					EffectiveDate: "2026-04-15",
					TaxYear:       2026,
					LinkedRefs:    []planning.AssetRef{"entity:ren"},
				},
				{
					ID:            "w2-2025-tagged",
					Kind:          planning.DocumentKindW2,
					Title:         "2025 W-2",
					URI:           "file:///demo/tax/w2-2025.pdf",
					SHA256:        testDocSHA1,
					EffectiveDate: "2026-01-31",
					TaxYear:       2025,
					LinkedRefs:    []planning.AssetRef{"entity:ren"},
				},
				{
					ID:            "paystub-untagged",
					Kind:          planning.DocumentKindPaystub,
					Title:         "June Paystub",
					URI:           "file:///demo/tax/paystub.pdf",
					SHA256:        testDocSHA2,
					EffectiveDate: "2026-06-30",
					LinkedRefs:    []planning.AssetRef{"entity:ren"},
				},
				{
					ID:            "roof-2026",
					Kind:          planning.DocumentKindCapitalImprovement,
					Title:         "2026 Roof Receipt",
					URI:           "file:///demo/home/roof-2026.pdf",
					SHA256:        testDocSHA3,
					EffectiveDate: "2026-05-10",
					TaxYear:       2026,
					LinkedRefs:    []planning.AssetRef{"property:home"},
				},
			}
			for _, doc := range docs {
				if _, err := h.SaveDocumentRef(ctx, planning.SaveDocumentRefRequest{
					Payload:     doc,
					EffectiveAt: doc.EffectiveDate,
				}); err != nil {
					t.Fatalf("SaveDocumentRef(%s): %v", doc.ID, err)
				}
			}

			// Omitted taxYear returns all 6 documents (backward compatible).
			all, err := h.ListDocumentRefs(ctx, planning.ListDocumentRefsRequest{})
			if err != nil || len(all) != 6 {
				t.Fatalf("ListDocumentRefs({}) = (%d, %v), want 6", len(all), err)
			}

			// TaxYear=2026 returns the 4 docs tagged 2026 in ascending ID order.
			ty2026, err := h.ListDocumentRefs(ctx, planning.ListDocumentRefsRequest{TaxYear: 2026})
			if err != nil {
				t.Fatalf("ListDocumentRefs(2026): %v", err)
			}
			got2026 := make([]string, len(ty2026))
			for i, e := range ty2026 {
				got2026[i] = e.Payload.ID
			}
			want2026 := []string{"est-q1-2026", "form-1099-2026", "k1-2026", "roof-2026"}
			if !slices.Equal(got2026, want2026) {
				t.Fatalf("ListDocumentRefs(2026) IDs = %v, want %v", got2026, want2026)
			}

			// Conjunctive TaxYear=2026 + LinkedRef=entity:ren returns est-q1-2026 and k1-2026 only.
			conj, err := h.ListDocumentRefs(ctx, planning.ListDocumentRefsRequest{
				TaxYear:   2026,
				LinkedRef: "entity:ren",
			})
			if err != nil {
				t.Fatalf("ListDocumentRefs(2026, entity:ren): %v", err)
			}
			gotConj := make([]string, len(conj))
			for i, e := range conj {
				gotConj[i] = e.Payload.ID
			}
			if !slices.Equal(gotConj, []string{"est-q1-2026", "k1-2026"}) {
				t.Fatalf("conjunctive filter IDs = %v, want [est-q1-2026 k1-2026]", gotConj)
			}

			// Non-matching taxYear returns empty non-nil slice.
			none, err := h.ListDocumentRefs(ctx, planning.ListDocumentRefsRequest{TaxYear: 2024})
			if err != nil || none == nil || len(none) != 0 {
				t.Fatalf("ListDocumentRefs(2024) = (%#v, %v), want empty non-nil slice", none, err)
			}

			// Storage VerifyReader confirms full DocumentRef/v1.1 parity with zero issues.
			if err := st.View(ctx, func(r household.Reader) error {
				_, issues, verifyErr := storage.VerifyReader(r, storage.Version)
				if verifyErr != nil {
					return verifyErr
				}
				if len(issues) != 0 {
					t.Fatalf("VerifyReader reported issues: %+v", issues)
				}
				return nil
			}); err != nil {
				t.Fatalf("VerifyReader: %v", err)
			}
		})
	}
}

func TestDocumentRefsAsOfFromReader(t *testing.T) {
	ctx := t.Context()

	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			h, st := openDocumentTestHousehold(t, backend)

			// Empty store returns empty non-nil slice.
			if err := st.View(ctx, func(r household.Reader) error {
				got, err := planning.DocumentRefsAsOfFromReader(ctx, r, "2026-06-15")
				if err != nil {
					return err
				}
				if got == nil || len(got) != 0 {
					t.Fatalf("empty store got = %#v, want empty non-nil slice", got)
				}
				return nil
			}); err != nil {
				t.Fatalf("empty view: %v", err)
			}

			// Save records out of ID order using nonexistent file:/// URIs (zero filesystem opens).
			zTrust, err := h.SaveDocumentRef(ctx, planning.SaveDocumentRefRequest{
				EffectiveAt: "2026-01-10",
				Payload: planning.DocumentRef{
					ID:            "z-trust",
					Kind:          planning.DocumentKindTrust,
					Title:         "Family Trust",
					URI:           "file:///nonexistent/vault/never-open/z-trust.pdf",
					SHA256:        testDocSHA1,
					EffectiveDate: "2026-01-10",
				},
			})
			if err != nil {
				t.Fatalf("SaveDocumentRef(z-trust): %v", err)
			}
			_ = zTrust

			aDeed1, err := h.SaveDocumentRef(ctx, planning.SaveDocumentRefRequest{
				EffectiveAt: "2026-02-01",
				Payload: planning.DocumentRef{
					ID:            "a-deed",
					Kind:          planning.DocumentKindDeed,
					Title:         "Home Deed v1",
					URI:           "file:///nonexistent/vault/never-open/deed-v1.pdf",
					SHA256:        testDocSHA1,
					EffectiveDate: "2026-02-01",
				},
			})
			if err != nil {
				t.Fatalf("SaveDocumentRef(a-deed v1): %v", err)
			}

			// Update a-deed at rev 2 on 2026-07-01.
			if _, err := h.SaveDocumentRef(ctx, planning.SaveDocumentRefRequest{
				EffectiveAt:      "2026-07-01",
				ExpectedRevision: aDeed1.Revision,
				Payload: planning.DocumentRef{
					ID:            "a-deed",
					Kind:          planning.DocumentKindDeed,
					Title:         "Home Deed v2",
					URI:           "file:///nonexistent/vault/never-open/deed-v2.pdf",
					SHA256:        testDocSHA2,
					EffectiveDate: "2026-07-01",
				},
			}); err != nil {
				t.Fatalf("SaveDocumentRef(a-deed v2): %v", err)
			}

			// Save m-will on 2026-03-01 and archive it on 2026-06-01.
			mWill, err := h.SaveDocumentRef(ctx, planning.SaveDocumentRefRequest{
				EffectiveAt: "2026-03-01",
				Payload: planning.DocumentRef{
					ID:            "m-will",
					Kind:          planning.DocumentKindWill,
					Title:         "Old Will",
					URI:           "file:///nonexistent/vault/never-open/old-will.pdf",
					SHA256:        testDocSHA3,
					EffectiveDate: "2026-03-01",
				},
			})
			if err != nil {
				t.Fatalf("SaveDocumentRef(m-will): %v", err)
			}
			if _, err := h.ArchiveDocumentRef(ctx, planning.ArchiveDocumentRefRequest{
				ID:               "m-will",
				EffectiveAt:      "2026-06-01",
				ExpectedRevision: mWill.Revision,
			}); err != nil {
				t.Fatalf("ArchiveDocumentRef(m-will): %v", err)
			}

			// Save a document whose envelope effectiveAt is earlier but payload effectiveDate is in the future.
			if _, err := h.SaveDocumentRef(ctx, planning.SaveDocumentRefRequest{
				EffectiveAt: "2026-04-01",
				Payload: planning.DocumentRef{
					ID:            "f-future-payload",
					Kind:          planning.DocumentKindWill,
					Title:         "Future Effective Will",
					URI:           "file:///nonexistent/vault/never-open/future-will.pdf",
					SHA256:        testDocSHA2,
					EffectiveDate: "2026-08-01",
				},
			}); err != nil {
				t.Fatalf("SaveDocumentRef(f-future-payload): %v", err)
			}

			// Seed a current-only legacy row (no revision row) to exercise decodeDocumentStoredEnvelope fallback.
			if err := st.Update(ctx, func(w household.Writer) error {
				legacyEnv := `{"schemaVersion":1,"revision":"1","status":"active","effectiveAt":"2026-05-01","recordedAt":"2026-05-01T00:00:00Z","payload":{"id":"b-legacy","kind":"deed","title":"Legacy Current Deed","uri":"file:///nonexistent/vault/legacy.pdf","sha256":"` + testDocSHA1 + `","effectiveDate":"2026-05-01","linkedRefs":[]}}`
				row, err := json.Marshal(storage.RevisionRecord{
					Revision: 1,
					Envelope: legacyEnv,
				})
				if err != nil {
					return err
				}
				return w.Put(storage.K("documentref", "b-legacy"), row)
			}); err != nil {
				t.Fatalf("seed legacy current row: %v", err)
			}

			readIDs := func(asOf string) ([]planning.DocumentRef, []string) {
				t.Helper()
				var docs []planning.DocumentRef
				if err := st.View(ctx, func(r household.Reader) error {
					var err error
					docs, err = planning.DocumentRefsAsOfFromReader(ctx, r, asOf)
					return err
				}); err != nil {
					t.Fatalf("DocumentRefsAsOfFromReader(%s): %v", asOf, err)
				}
				ids := make([]string, len(docs))
				for i, d := range docs {
					ids[i] = d.ID
				}
				return docs, ids
			}

			// 2026-04-15: a-deed (v1), m-will (active before archive), z-trust; b-legacy and f-future-payload excluded.
			docsApr, idsApr := readIDs("2026-04-15")
			if !slices.Equal(idsApr, []string{"a-deed", "m-will", "z-trust"}) {
				t.Fatalf("2026-04-15 IDs = %v, want [a-deed m-will z-trust]", idsApr)
			}
			if docsApr[0].Title != "Home Deed v1" || docsApr[0].SHA256 != testDocSHA1 {
				t.Fatalf("2026-04-15 a-deed = %+v, want v1", docsApr[0])
			}

			// 2026-06-15: a-deed (still v1), b-legacy (active), z-trust; m-will archived, f-future-payload still future.
			docsJun, idsJun := readIDs("2026-06-15")
			if !slices.Equal(idsJun, []string{"a-deed", "b-legacy", "z-trust"}) {
				t.Fatalf("2026-06-15 IDs = %v, want [a-deed b-legacy z-trust]", idsJun)
			}
			if docsJun[0].Title != "Home Deed v1" || docsJun[0].URI != "file:///nonexistent/vault/never-open/deed-v1.pdf" {
				t.Fatalf("2026-06-15 a-deed = %+v, want v1", docsJun[0])
			}

			// 2026-08-15: a-deed (v2), b-legacy, f-future-payload, z-trust.
			docsAug, idsAug := readIDs("2026-08-15")
			if !slices.Equal(idsAug, []string{"a-deed", "b-legacy", "f-future-payload", "z-trust"}) {
				t.Fatalf("2026-08-15 IDs = %v, want [a-deed b-legacy f-future-payload z-trust]", idsAug)
			}
			if docsAug[0].Title != "Home Deed v2" || docsAug[0].SHA256 != testDocSHA2 {
				t.Fatalf("2026-08-15 a-deed = %+v, want v2", docsAug[0])
			}
		})
	}

	t.Run("validation_cancellation_and_future_schema", func(t *testing.T) {
		if _, err := planning.DocumentRefsAsOfFromReader(ctx, nil, "2026-06-15"); !errors.Is(err, planning.ErrInvalidInput) {
			t.Fatalf("nil reader err = %v, want ErrInvalidInput", err)
		}
		_, st := openDocumentTestHousehold(t, "memory")
		_ = st.View(ctx, func(r household.Reader) error {
			if _, err := planning.DocumentRefsAsOfFromReader(ctx, r, "2026-02-30"); !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("bad asOf err = %v, want ErrInvalidInput", err)
			} else if ptr, _ := contractjson.Pointer(err); ptr != "/asOf" {
				t.Fatalf("bad asOf pointer = %q, want /asOf", ptr)
			}
			canceledCtx, cancel := context.WithCancel(ctx)
			cancel()
			if _, err := planning.DocumentRefsAsOfFromReader(canceledCtx, r, "2026-06-15"); !errors.Is(err, context.Canceled) {
				t.Fatalf("canceled ctx err = %v, want context.Canceled", err)
			}
			return nil
		})

		if err := st.Update(ctx, func(w household.Writer) error {
			row, err := json.Marshal(storage.RevisionRecord{
				Revision: 1,
				Envelope: `{"schemaVersion":99,"revision":"1","status":"active","effectiveAt":"2026-05-01","recordedAt":"2026-05-01T12:00:00Z","payload":{"id":"future-doc"}}`,
			})
			if err != nil {
				return err
			}
			return w.Put(household.Key{Collection: "v1/documentrefrev", Parts: []string{"future-doc", storage.FormatRevisionKey(1)}}, row)
		}); err != nil {
			t.Fatalf("seed v99 rev: %v", err)
		}
		_ = st.View(ctx, func(r household.Reader) error {
			if _, err := planning.DocumentRefsAsOfFromReader(ctx, r, "2026-06-15"); !errors.Is(err, planning.ErrUnsupportedSchemaVersion) {
				t.Fatalf("v99 err = %v, want ErrUnsupportedSchemaVersion", err)
			}
			return nil
		})
	})
}
