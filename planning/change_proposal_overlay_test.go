package planning

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

func openOverlayTestStore(t *testing.T, backend string) (household.Store, string) {
	t.Helper()
	switch backend {
	case "memory":
		st := memory.New()
		t.Cleanup(func() { _ = st.Close() })
		return st, ""
	case "sqlite":
		requireSQLite(t)
		dbPath := filepath.Join(t.TempDir(), "overlay.db")
		st, err := storage.OpenStore(t.Context(), dbPath)
		if err != nil {
			t.Fatalf("storage.OpenStore(%q): %v", dbPath, err)
		}
		t.Cleanup(func() { _ = st.Close() })
		return st, dbPath
	default:
		t.Fatalf("unknown backend %q", backend)
		return nil, ""
	}
}

func sha256File(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("os.ReadFile(%q): %v", path, err)
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func stateDigest(t *testing.T, ctx context.Context, st household.Store) string {
	t.Helper()
	h, err := WithStore(st)
	if err != nil {
		t.Fatalf("WithStore: %v", err)
	}
	state, err := h.StateSummary(ctx)
	if err != nil {
		t.Fatalf("StateSummary: %v", err)
	}
	return state.Digest
}

func TestOverlayReaderWriterCRUDScanAndIsolation(t *testing.T) {
	ctx := t.Context()

	t.Run("nil_base_empty_overlay", func(t *testing.T) {
		ov := newOverlayReaderWriter(nil)
		k := household.Key{Collection: "contract", Parts: []string{"a", "1"}}
		if _, err := ov.Get(k); !errors.Is(err, household.ErrNotFound) {
			t.Fatalf("Get on empty overlay err = %v, want ErrNotFound", err)
		}
		rows, err := ov.Scan("contract", household.ScanOptions{})
		if err != nil {
			t.Fatalf("Scan on empty overlay: %v", err)
		}
		if rows == nil || len(rows) != 0 {
			t.Fatalf("Scan on empty overlay = %#v, want empty non-nil slice", rows)
		}
		if err := ov.Put(k, []byte("val-1")); err != nil {
			t.Fatalf("Put: %v", err)
		}
		got, err := ov.Get(k)
		if err != nil || string(got) != "val-1" {
			t.Fatalf("Get after Put = %q, %v; want val-1", string(got), err)
		}
		if err := ov.Delete(k); err != nil {
			t.Fatalf("Delete: %v", err)
		}
		if _, err := ov.Get(k); !errors.Is(err, household.ErrNotFound) {
			t.Fatalf("Get after Delete err = %v, want ErrNotFound", err)
		}
	})

	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			st, dbPath := openOverlayTestStore(t, backend)

			// Seed deterministic base rows in a valid SQLite/Memory relation:
			// v1/householdentityrev has 2 key parts (id, revision_key) and fields (revision, envelope_json).
			revRow := func(rev int64, tag string) []byte {
				return []byte(`{"envelope_json":"{\"tag\":\"` + tag + `\"}","revision":` + RevisionFromInt64(rev).String() + `}`)
			}
			k := func(id, revKey string) household.Key {
				return household.Key{Collection: householdEntityRevisionCollection, Parts: []string{id, revKey}}
			}

			if err := st.Update(ctx, func(w household.Writer) error {
				seed := []struct {
					key household.Key
					val []byte
				}{
					{k("a", "00000000000000000001"), revRow(1, "base-a-1")},
					{k("a", "00000000000000000002"), revRow(2, "base-a-2")},
					{k("a", "00000000000000000003"), revRow(3, "base-a-3")},
					{k("ab", "00000000000000000001"), revRow(1, "base-ab-1")},
					{k("b", "00000000000000000001"), revRow(1, "base-b-1")},
				}
				for _, item := range seed {
					if err := w.Put(item.key, item.val); err != nil {
						return err
					}
				}
				return nil
			}); err != nil {
				t.Fatalf("seed base: %v", err)
			}

			beforeDigest := stateDigest(t, ctx, st)
			var beforeHash string
			if dbPath != "" {
				// Close and reopen read-only hash check after View.
				if err := st.Close(); err != nil {
					t.Fatalf("close before hash: %v", err)
				}
				beforeHash = sha256File(t, dbPath)
				var err error
				st, err = storage.OpenStore(ctx, dbPath)
				if err != nil {
					t.Fatalf("reopen sqlite: %v", err)
				}
				t.Cleanup(func() { _ = st.Close() })
			}

			if err := st.View(ctx, func(r household.Reader) error {
				ov := newOverlayReaderWriter(r)

				// 1. Validation errors match household contract.
				invalidKeys := []household.Key{
					{Collection: "v1/householdentityrev\x00bad", Parts: []string{"a", "00000000000000000001"}},
					{Collection: householdEntityRevisionCollection, Parts: []string{"a\x00b", "00000000000000000001"}},
					{Collection: householdEntityRevisionCollection, Parts: []string{"a", "1\x00"}},
					{Collection: householdEntityRevisionCollection},
				}
				for _, ik := range invalidKeys {
					if _, err := ov.Get(ik); err == nil || errors.Is(err, household.ErrNotFound) {
						t.Fatalf("Get(%+v) err = %v, want validation error", ik, err)
					}
					if err := ov.Put(ik, []byte("x")); err == nil {
						t.Fatalf("Put(%+v) expected validation error", ik)
					}
					if err := ov.Delete(ik); err == nil {
						t.Fatalf("Delete(%+v) expected validation error", ik)
					}
				}
				invalidScans := []household.ScanOptions{
					{Prefix: []string{"a\x00"}},
					{After: []string{"a", "1\x00"}},
					{Limit: -1},
				}
				for _, opt := range invalidScans {
					if _, err := ov.Scan(householdEntityRevisionCollection, opt); err == nil {
						t.Fatalf("Scan(%+v) expected validation error", opt)
					}
				}
				if _, err := ov.Scan("v1/bad\x00col", household.ScanOptions{}); err == nil {
					t.Fatalf("Scan with NUL collection expected validation error")
				}

				// 2. Delete base keys, overwrite base key, insert new keys, delete missing key.
				if err := ov.Delete(k("a", "00000000000000000001")); err != nil {
					t.Fatalf("Delete base a/1: %v", err)
				}
				if err := ov.Delete(k("a", "00000000000000000002")); err != nil {
					t.Fatalf("Delete base a/2: %v", err)
				}
				if err := ov.Delete(k("missing", "00000000000000000099")); err != nil {
					t.Fatalf("Delete missing key should succeed: %v", err)
				}
				if _, err := ov.Get(k("a", "00000000000000000001")); !errors.Is(err, household.ErrNotFound) {
					t.Fatalf("Get deleted a/1 err = %v, want ErrNotFound", err)
				}

				// Resurrect deleted key a/2 with new payload and verify owned-copy semantics.
				inputParts := []string{"a", "00000000000000000002"}
				inputVal := revRow(2, "overlay-a-2-resurrected")
				if err := ov.Put(household.Key{Collection: householdEntityRevisionCollection, Parts: inputParts}, inputVal); err != nil {
					t.Fatalf("Put resurrected a/2: %v", err)
				}
				inputParts[0] = "mutated"
				inputVal[0] = 'X'

				gotA2, err := ov.Get(k("a", "00000000000000000002"))
				if err != nil {
					t.Fatalf("Get resurrected a/2: %v", err)
				}
				if !bytes.Equal(gotA2, revRow(2, "overlay-a-2-resurrected")) {
					t.Fatalf("Get a/2 = %q, want unmutated resurrected value", string(gotA2))
				}
				gotA2[0] = 'Y'
				gotA2Again, err := ov.Get(k("a", "00000000000000000002"))
				if err != nil || !bytes.Equal(gotA2Again, revRow(2, "overlay-a-2-resurrected")) {
					t.Fatalf("Get a/2 aliased returned slice: %q, %v", string(gotA2Again), err)
				}

				// Overwrite existing base key b/1 and insert new key a/4 and a/0 (before base) and aa/1.
				if err := ov.Put(k("b", "00000000000000000001"), revRow(1, "overlay-b-1")); err != nil {
					t.Fatalf("Put overwrite b/1: %v", err)
				}
				if err := ov.Put(k("a", "00000000000000000004"), revRow(4, "overlay-a-4")); err != nil {
					t.Fatalf("Put new a/4: %v", err)
				}
				if err := ov.Put(k("aa", "00000000000000000001"), revRow(1, "overlay-aa-1")); err != nil {
					t.Fatalf("Put new aa/1: %v", err)
				}
				// Insert and immediately delete a brand-new key.
				if err := ov.Put(k("a", "00000000000000000099"), revRow(99, "ephemeral")); err != nil {
					t.Fatalf("Put ephemeral: %v", err)
				}
				if err := ov.Delete(k("a", "00000000000000000099")); err != nil {
					t.Fatalf("Delete ephemeral: %v", err)
				}

				// 3. PrefixScan for "a" must NOT include "aa" or "ab" and must sort lexicographically.
				prefixRows, err := ov.PrefixScan(householdEntityRevisionCollection, "a")
				if err != nil {
					t.Fatalf("PrefixScan(a): %v", err)
				}
				wantAParts := [][]string{
					{"a", "00000000000000000002"},
					{"a", "00000000000000000003"},
					{"a", "00000000000000000004"},
				}
				if len(prefixRows) != len(wantAParts) {
					t.Fatalf("PrefixScan(a) len = %d, want %d: %+v", len(prefixRows), len(wantAParts), prefixRows)
				}
				for i, want := range wantAParts {
					if !slices.Equal(prefixRows[i].Parts, want) {
						t.Fatalf("PrefixScan(a)[%d].Parts = %v, want %v", i, prefixRows[i].Parts, want)
					}
				}
				if !bytes.Contains(prefixRows[0].Value, []byte("overlay-a-2-resurrected")) {
					t.Fatalf("PrefixScan(a)[0].Value = %q, want overlay-a-2-resurrected", string(prefixRows[0].Value))
				}
				if !bytes.Contains(prefixRows[1].Value, []byte("base-a-3")) {
					t.Fatalf("PrefixScan(a)[1].Value = %q, want base-a-3", string(prefixRows[1].Value))
				}
				if !bytes.Contains(prefixRows[2].Value, []byte("overlay-a-4")) {
					t.Fatalf("PrefixScan(a)[2].Value = %q, want overlay-a-4", string(prefixRows[2].Value))
				}

				// 4. Limit must apply AFTER tombstones: delete a/2 as well, then Scan(Limit: 1) must still return a/3!
				if err := ov.Delete(k("a", "00000000000000000002")); err != nil {
					t.Fatalf("Delete a/2 again: %v", err)
				}
				limRows, err := ov.Scan(householdEntityRevisionCollection, household.ScanOptions{
					Prefix: []string{"a"},
					Limit:  1,
				})
				if err != nil {
					t.Fatalf("Scan Limit=1 after deletes: %v", err)
				}
				if len(limRows) != 1 || !slices.Equal(limRows[0].Parts, []string{"a", "00000000000000000003"}) {
					t.Fatalf("Scan Limit=1 after deletes = %+v, want [a 00000000000000000003]", limRows)
				}

				// 5. Reverse + Limit + After pagination across merged base and overlay keys.
				// Remaining keys across collection:
				//   (a, 0003) [base], (a, 0004) [overlay], (aa, 0001) [overlay], (ab, 0001) [base], (b, 0001) [overlay]
				page1, err := ov.Scan(householdEntityRevisionCollection, household.ScanOptions{
					Reverse: true,
					Limit:   2,
				})
				if err != nil {
					t.Fatalf("Reverse page1: %v", err)
				}
				if len(page1) != 2 ||
					!slices.Equal(page1[0].Parts, []string{"b", "00000000000000000001"}) ||
					!slices.Equal(page1[1].Parts, []string{"ab", "00000000000000000001"}) {
					t.Fatalf("Reverse page1 = %+v", page1)
				}
				if !bytes.Contains(page1[0].Value, []byte("overlay-b-1")) {
					t.Fatalf("Reverse page1[0] = %q, want overlay-b-1", string(page1[0].Value))
				}
				page2, err := ov.Scan(householdEntityRevisionCollection, household.ScanOptions{
					After:   page1[1].Parts,
					Reverse: true,
					Limit:   2,
				})
				if err != nil {
					t.Fatalf("Reverse page2: %v", err)
				}
				if len(page2) != 2 ||
					!slices.Equal(page2[0].Parts, []string{"aa", "00000000000000000001"}) ||
					!slices.Equal(page2[1].Parts, []string{"a", "00000000000000000004"}) {
					t.Fatalf("Reverse page2 = %+v", page2)
				}
				page3, err := ov.Scan(householdEntityRevisionCollection, household.ScanOptions{
					After:   page2[1].Parts,
					Reverse: true,
					Limit:   2,
				})
				if err != nil {
					t.Fatalf("Reverse page3: %v", err)
				}
				if len(page3) != 1 || !slices.Equal(page3[0].Parts, []string{"a", "00000000000000000003"}) {
					t.Fatalf("Reverse page3 = %+v", page3)
				}

				// Forward After pagination across interleaved base + overlay keys.
				fwd, err := ov.Scan(householdEntityRevisionCollection, household.ScanOptions{
					After: []string{"a", "00000000000000000003"},
					Limit: 2,
				})
				if err != nil {
					t.Fatalf("Forward After: %v", err)
				}
				if len(fwd) != 2 ||
					!slices.Equal(fwd[0].Parts, []string{"a", "00000000000000000004"}) ||
					!slices.Equal(fwd[1].Parts, []string{"aa", "00000000000000000001"}) {
					t.Fatalf("Forward After = %+v", fwd)
				}

				// Underlying read-only reader inside the same transaction MUST still see original base values!
				baseA1, err := r.Get(k("a", "00000000000000000001"))
				if err != nil || !bytes.Contains(baseA1, []byte("base-a-1")) {
					t.Fatalf("underlying reader mutated for a/1: %q, %v", string(baseA1), err)
				}
				baseB1, err := r.Get(k("b", "00000000000000000001"))
				if err != nil || !bytes.Contains(baseB1, []byte("base-b-1")) {
					t.Fatalf("underlying reader mutated for b/1: %q, %v", string(baseB1), err)
				}
				if _, err := r.Get(k("aa", "00000000000000000001")); !errors.Is(err, household.ErrNotFound) {
					t.Fatalf("underlying reader unexpectedly has aa/1: %v", err)
				}

				return nil
			}); err != nil {
				t.Fatalf("View: %v", err)
			}

			// Verify snapshot digest and SQLite file bytes are bit-identical after View.
			afterDigest := stateDigest(t, ctx, st)
			if afterDigest != beforeDigest {
				t.Fatalf("snapshot digest changed: before=%s after=%s", beforeDigest, afterDigest)
			}
			if dbPath != "" {
				if err := st.Close(); err != nil {
					t.Fatalf("close after View: %v", err)
				}
				afterHash := sha256File(t, dbPath)
				if afterHash != beforeHash {
					t.Fatalf("sqlite file modified by overlay dry-run: before=%s after=%s", beforeHash, afterHash)
				}
			}
		})
	}
}

func TestOverlayKeyPartsNoCollision(t *testing.T) {
	ov := newOverlayReaderWriter(nil)
	cases := []struct {
		parts []string
		val   string
	}{
		{[]string{"a", "bc"}, "v-a-bc"},
		{[]string{"ab", "c"}, "v-ab-c"},
		{[]string{"a"}, "v-a"},
		{[]string{"a", ""}, "v-a-empty"},
		{[]string{""}, "v-empty"},
		{[]string{"", ""}, "v-empty-empty"},
		{[]string{"", "bin"}, "v-empty-bin"},
	}
	for _, tc := range cases {
		if err := ov.Put(household.Key{Collection: "col", Parts: tc.parts}, []byte(tc.val)); err != nil {
			t.Fatalf("Put(%v): %v", tc.parts, err)
		}
	}
	for _, tc := range cases {
		got, err := ov.Get(household.Key{Collection: "col", Parts: tc.parts})
		if err != nil || string(got) != tc.val {
			t.Fatalf("Get(%v) = %q, %v; want %q", tc.parts, string(got), err, tc.val)
		}
	}
	// PrefixScan with empty-string component matches only keys whose first part is "".
	emptyPrefix, err := ov.PrefixScan("col", "")
	if err != nil {
		t.Fatalf("PrefixScan(\"\"): %v", err)
	}
	if len(emptyPrefix) != 3 {
		t.Fatalf("PrefixScan(\"\") len = %d, want 3: %+v", len(emptyPrefix), emptyPrefix)
	}
	// Deleting ["a"] must not delete ["a", ""].
	if err := ov.Delete(household.Key{Collection: "col", Parts: []string{"a"}}); err != nil {
		t.Fatalf("Delete([a]): %v", err)
	}
	if _, err := ov.Get(household.Key{Collection: "col", Parts: []string{"a"}}); !errors.Is(err, household.ErrNotFound) {
		t.Fatalf("Get([a]) after Delete err = %v, want ErrNotFound", err)
	}
	if got, err := ov.Get(household.Key{Collection: "col", Parts: []string{"a", ""}}); err != nil || string(got) != "v-a-empty" {
		t.Fatalf("Get([a, \"\"]) affected by Delete([a]): %q, %v", string(got), err)
	}
}

func seedOverlayBaseHousehold(t *testing.T, ctx context.Context, st household.Store) {
	t.Helper()
	h, err := WithStore(st)
	if err != nil {
		t.Fatalf("WithStore: %v", err)
	}
	if _, err := h.SaveHouseholdEntity(ctx, SaveHouseholdEntityRequest{
		Payload: HouseholdEntity{
			ID:          "base-person",
			Kind:        HouseholdEntityPerson,
			DisplayName: "Base Person",
		},
		EffectiveAt: "2026-01-01",
	}); err != nil {
		t.Fatalf("seed base entity: %v", err)
	}
	if _, err := h.SaveInvestmentAccount(ctx, SaveInvestmentAccountRequest{
		Account: InvestmentAccount{
			ID:          "ira-1",
			Name:        "Traditional IRA",
			Owners:      []string{"Alex"},
			Institution: "Vanguard",
			Kind:        "traditional-ira",
			AsOf:        "2026-01-01",
			Balance:     Balance{USDFromCents(2500000), true},
		},
	}); err != nil {
		t.Fatalf("seed investment account: %v", err)
	}
	if _, err := h.SaveEntry(ctx, Entry{
		ID:        "exp-life-premium",
		Kind:      "expense",
		Name:      "Term Life Premium",
		Amount:    USDFromCents(120000),
		Frequency: "annual",
		StartDate: "2026-01-15",
	}, ""); err != nil {
		t.Fatalf("seed recurring expense: %v", err)
	}
}

func runC1C5IntraBatchSequence(t *testing.T, tx household.Writer, now time.Time) map[string]Revision {
	t.Helper()
	wantRecordedAt := now.UTC().Format(time.RFC3339Nano)
	revs := make(map[string]Revision)

	// 1. Create C1 HouseholdEntities (alex, jordan, oak-trust).
	alexEnv, err := saveHouseholdEntityTx(tx, now, SaveHouseholdEntityRequest{
		Payload: HouseholdEntity{
			ID:          "alex",
			Kind:        HouseholdEntityPerson,
			DisplayName: "Alex Rivera",
		},
		EffectiveAt: "2026-06-01",
		ProposalID:  "prop-overlay-1",
	})
	if err != nil {
		t.Fatalf("saveHouseholdEntityTx(alex): %v", err)
	}
	if alexEnv.Revision != "1" || alexEnv.RecordedAt != wantRecordedAt || alexEnv.ProposalID != "prop-overlay-1" {
		t.Fatalf("unexpected alex envelope: %+v", alexEnv)
	}
	revs["entity:alex:create"] = alexEnv.Revision

	jordanEnv, err := saveHouseholdEntityTx(tx, now, SaveHouseholdEntityRequest{
		Payload: HouseholdEntity{
			ID:          "jordan",
			Kind:        HouseholdEntityPerson,
			DisplayName: "Jordan Rivera",
		},
		EffectiveAt: "2026-06-01",
		ProposalID:  "prop-overlay-1",
	})
	if err != nil {
		t.Fatalf("saveHouseholdEntityTx(jordan): %v", err)
	}
	revs["entity:jordan:create"] = jordanEnv.Revision

	trustEnv, err := saveHouseholdEntityTx(tx, now, SaveHouseholdEntityRequest{
		Payload: HouseholdEntity{
			ID:          "oak-trust",
			Kind:        HouseholdEntityTrust,
			DisplayName: "Oak Family Revocable Trust",
		},
		EffectiveAt: "2026-06-01",
		ProposalID:  "prop-overlay-1",
	})
	if err != nil {
		t.Fatalf("saveHouseholdEntityTx(oak-trust): %v", err)
	}
	revs["entity:oak-trust:create"] = trustEnv.Revision

	// 2. Create C1 EstateInstrument referencing intra-batch oak-trust & alex.
	instEnv, err := saveEstateInstrumentTx(tx, now, SaveEstateInstrumentRequest{
		Payload: EstateInstrument{
			ID:          "oak-trust-doc",
			Kind:        EstateInstrumentRevocableTrust,
			SubjectRefs: []AssetRef{"entity:oak-trust"},
			Appointments: []EstateAppointment{
				{Role: EstateRoleTrustee, EntityRef: "entity:alex", Priority: 1},
				{Role: EstateRoleSuccessorTrustee, EntityRef: "entity:jordan", Priority: 1},
			},
		},
		EffectiveAt:   "2026-06-01",
		ActorEntityID: "alex",
		ProposalID:    "prop-overlay-1",
	})
	if err != nil {
		t.Fatalf("saveEstateInstrumentTx: %v", err)
	}
	if instEnv.Revision != "1" || instEnv.RecordedAt != wantRecordedAt {
		t.Fatalf("unexpected estate instrument envelope: %+v", instEnv)
	}
	revs["instrument:oak-trust-doc:create"] = instEnv.Revision

	// 3. Create C1 OwnershipEdge referencing base account:ira-1 + intra-batch entities.
	edgeEnv, err := saveOwnershipEdgeTx(tx, now, SaveOwnershipEdgeRequest{
		Payload: OwnershipEdge{
			AssetRef: "account:ira-1",
			CurrentTitling: OwnershipTitle{
				Kind:       OwnershipTitleIndividual,
				HolderRefs: []AssetRef{"entity:alex"},
			},
			TargetTitling: OwnershipTitle{
				Kind:       OwnershipTitleIndividual,
				HolderRefs: []AssetRef{"entity:alex"},
			},
			FundingStatus: OwnershipFundingIntentionallyOutside,
			Owners: []OwnershipShare{
				{EntityRef: "entity:alex", Bps: 10000},
			},
			Beneficiaries: BeneficiaryDesignations{
				Applicability: BeneficiaryApplicabilityDesignated,
				Primary:       []OwnershipShare{{EntityRef: "entity:jordan", Bps: 10000}},
				Contingent:    []OwnershipShare{{EntityRef: "entity:oak-trust", Bps: 10000}},
			},
		},
		EffectiveAt:   "2026-06-01",
		ActorEntityID: "alex",
		ProposalID:    "prop-overlay-1",
	})
	if err != nil {
		t.Fatalf("saveOwnershipEdgeTx: %v", err)
	}
	revs["edge:account:ira-1:create"] = edgeEnv.Revision

	// Referential guard inside overlay: archiving alex while referenced by edge/instrument must fail.
	if _, err := archiveHouseholdEntityTx(tx, now, ArchiveHouseholdEntityRequest{
		ID:               "alex",
		EffectiveAt:      "2026-06-02",
		ExpectedRevision: "1",
		ProposalID:       "prop-overlay-1",
	}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("archiveHouseholdEntityTx(referenced alex) err = %v, want ErrInvalidInput", err)
	}

	// 4. Create C2 DocumentRefs referencing intra-batch entities.
	docTrustEnv, err := saveDocumentRefTx(tx, now, SaveDocumentRefRequest{
		Payload: DocumentRef{
			ID:            "doc-trust-2026",
			Kind:          DocumentKindTrust,
			Title:         "Executed Oak Family Trust",
			URI:           "file:///vault/oak-trust-2026.pdf",
			SHA256:        "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
			EffectiveDate: "2026-06-01",
			LinkedRefs:    []AssetRef{"entity:oak-trust", "entity:alex"},
		},
		EffectiveAt:   "2026-06-01",
		ActorEntityID: "alex",
		ProposalID:    "prop-overlay-1",
	})
	if err != nil {
		t.Fatalf("saveDocumentRefTx(doc-trust-2026): %v", err)
	}
	revs["doc:doc-trust-2026:create"] = docTrustEnv.Revision

	docPolicyEnv, err := saveDocumentRefTx(tx, now, SaveDocumentRefRequest{
		Payload: DocumentRef{
			ID:            "doc-life-dec",
			Kind:          DocumentKindPolicyDec,
			Title:         "Term Life Declarations",
			URI:           "file:///vault/life-dec-2026.pdf",
			SHA256:        "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210",
			EffectiveDate: "2026-06-01",
			LinkedRefs:    []AssetRef{"entity:alex", "doc:doc-trust-2026"},
		},
		EffectiveAt:   "2026-06-01",
		ActorEntityID: "alex",
		ProposalID:    "prop-overlay-1",
	})
	if err != nil {
		t.Fatalf("saveDocumentRefTx(doc-life-dec): %v", err)
	}
	revs["doc:doc-life-dec:create"] = docPolicyEnv.Revision

	// 5. Create C2 AdvisorContact referencing intra-batch document & entity.
	advisorEnv, err := saveAdvisorContactTx(tx, now, SaveAdvisorContactRequest{
		Payload: AdvisorContact{
			ID:         "attorney-chen",
			Role:       AdvisorRoleEstateAttorney,
			Name:       "Maya Chen",
			Firm:       "Chen Estate Law",
			LinkedRefs: []AssetRef{"doc:doc-trust-2026", "entity:oak-trust"},
		},
		EffectiveAt:   "2026-06-01",
		ActorEntityID: "alex",
		SourceDocID:   "doc-trust-2026",
		ProposalID:    "prop-overlay-1",
	})
	if err != nil {
		t.Fatalf("saveAdvisorContactTx: %v", err)
	}
	revs["advisor:attorney-chen:create"] = advisorEnv.Revision

	// 6. Create C3 OtherAsset referencing intra-batch DocumentRef.
	valUSD := USDFromCents(5000000)
	assetEnv, err := saveOtherAssetTx(tx, now, SaveOtherAssetRequest{
		Payload: OtherAsset{
			ID:             "art-collection",
			Kind:           OtherAssetCollectible,
			Name:           "Appraised Modern Art",
			ValuationUSD:   &valUSD,
			ValuedAsOf:     "2026-06-01",
			CustodyNote:    "Stored in climate-controlled home gallery",
			DocumentRefIDs: []string{"doc-trust-2026"},
		},
		EffectiveAt:   "2026-06-01",
		ActorEntityID: "alex",
		SourceDocID:   "doc-trust-2026",
		ProposalID:    "prop-overlay-1",
	})
	if err != nil {
		t.Fatalf("saveOtherAssetTx: %v", err)
	}
	revs["other:art-collection:create"] = assetEnv.Revision

	// 7. Create C4 InsurancePolicy referencing intra-batch entities, other asset, document, and base recurring expense.
	policyEnv, err := saveInsurancePolicyTx(tx, now, SaveInsurancePolicyRequest{
		Payload: InsurancePolicy{
			ID:              "term-life-20",
			Kind:            InsurancePolicyTermLife,
			Carrier:         "Pacific Mutual",
			PolicyNumber:    "POL-2026-0001",
			InsuredEntityID: "alex",
			OwnerEntityID:   "oak-trust",
			LinkedAssetRef:  "other:art-collection",
			LinkedExpenseID: "exp-life-premium",
			CoverageAmount:  USDFromCents(200000000),
			Deductible:      USDFromCents(0),
			AnnualPremium:   USDFromCents(120000),
			RenewalDate:     "2027-06-01",
			TermEndDate:     "2046-06-01",
			Beneficiaries: &PolicyBeneficiaries{
				Primary: []PolicyBeneficiaryShare{{EntityID: "jordan", Bps: 10000}},
			},
			DocumentRefIDs: []string{"doc-life-dec"},
		},
		EffectiveAt:   "2026-06-01",
		ActorEntityID: "alex",
		SourceDocID:   "doc-life-dec",
		ProposalID:    "prop-overlay-1",
	})
	if err != nil {
		t.Fatalf("saveInsurancePolicyTx: %v", err)
	}
	revs["policy:term-life-20:create"] = policyEnv.Revision

	// 8. Create, update, archive, and re-adopt C5 HouseholdMandate citing intra-batch doc-trust-2026.
	if _, _, err := readActiveDocumentRef(tx, "doc-trust-2026"); err != nil {
		t.Fatalf("readActiveDocumentRef(doc-trust-2026) inside tx: %v", err)
	}
	mandate1, err := saveHouseholdMandateTx(tx, now, SaveHouseholdMandateRequest{
		Payload:       sampleCRUDMandate(),
		EffectiveAt:   "2026-06-01",
		ActorEntityID: "alex",
		SourceDocID:   "doc-trust-2026",
		ProposalID:    "prop-overlay-1",
	})
	if err != nil {
		t.Fatalf("saveHouseholdMandateTx(create): %v", err)
	}
	revs["mandate:create"] = mandate1.Revision

	mandateUpdated := sampleCRUDMandate()
	mandateUpdated.CashReserveFloor = USDFromCents(3000000)
	mandate2, err := saveHouseholdMandateTx(tx, now, SaveHouseholdMandateRequest{
		Payload:          mandateUpdated,
		EffectiveAt:      "2026-06-02",
		ExpectedRevision: mandate1.Revision,
		ActorEntityID:    "alex",
		SourceDocID:      "doc-trust-2026",
		ProposalID:       "prop-overlay-1",
	})
	if err != nil {
		t.Fatalf("saveHouseholdMandateTx(update): %v", err)
	}
	if mandate2.Revision != "2" {
		t.Fatalf("mandate update revision = %q, want 2", mandate2.Revision)
	}
	revs["mandate:update"] = mandate2.Revision

	// Bi-temporal read inside overlay sees both rev 1 and rev 2.
	asOf1, ok, err := readMandateAsOfTx(tx, "2026-06-01")
	if err != nil || !ok || asOf1.Revision != "1" {
		t.Fatalf("readMandateAsOfTx(2026-06-01) = %+v, %v, %v; want rev 1", asOf1, ok, err)
	}
	asOf2, ok, err := readMandateAsOfTx(tx, "2026-06-02")
	if err != nil || !ok || asOf2.Revision != "2" {
		t.Fatalf("readMandateAsOfTx(2026-06-02) = %+v, %v, %v; want rev 2", asOf2, ok, err)
	}

	mandateArch, err := archiveHouseholdMandateTx(tx, now, ArchiveHouseholdMandateRequest{
		EffectiveAt:      "2026-06-03",
		ExpectedRevision: mandate2.Revision,
		ActorEntityID:    "alex",
		SourceDocID:      "doc-trust-2026",
		ProposalID:       "prop-overlay-1",
	})
	if err != nil {
		t.Fatalf("archiveHouseholdMandateTx: %v", err)
	}
	if mandateArch.Revision != "3" || mandateArch.Status != EnvelopeStatusTombstoned {
		t.Fatalf("unexpected archived mandate: %+v", mandateArch)
	}
	revs["mandate:archive"] = mandateArch.Revision

	mandateReadopt, err := saveHouseholdMandateTx(tx, now, SaveHouseholdMandateRequest{
		Payload:       mandateUpdated,
		EffectiveAt:   "2026-06-04",
		ActorEntityID: "alex",
		SourceDocID:   "doc-trust-2026",
		ProposalID:    "prop-overlay-1",
	})
	if err != nil {
		t.Fatalf("saveHouseholdMandateTx(re-adopt): %v", err)
	}
	if mandateReadopt.Revision != "4" || mandateReadopt.Status != EnvelopeStatusActive {
		t.Fatalf("unexpected re-adopted mandate: %+v", mandateReadopt)
	}
	revs["mandate:readopt"] = mandateReadopt.Revision

	// 9. Archive remaining 7 domains in dependency order inside the same tx/overlay.
	if env, err := archiveInsurancePolicyTx(tx, now, ArchiveInsurancePolicyRequest{
		ID:               "term-life-20",
		EffectiveAt:      "2026-06-05",
		ExpectedRevision: policyEnv.Revision,
		ActorEntityID:    "alex",
		ProposalID:       "prop-overlay-1",
	}); err != nil || env.Revision != "2" || env.Status != EnvelopeStatusTombstoned {
		t.Fatalf("archiveInsurancePolicyTx: %+v, %v", env, err)
	} else {
		revs["policy:term-life-20:archive"] = env.Revision
	}

	if env, err := archiveOtherAssetTx(tx, now, ArchiveOtherAssetRequest{
		ID:               "art-collection",
		EffectiveAt:      "2026-06-05",
		ExpectedRevision: assetEnv.Revision,
		ActorEntityID:    "alex",
		ProposalID:       "prop-overlay-1",
	}); err != nil || env.Revision != "2" || env.Status != EnvelopeStatusTombstoned {
		t.Fatalf("archiveOtherAssetTx: %+v, %v", env, err)
	} else {
		revs["other:art-collection:archive"] = env.Revision
	}

	if env, err := archiveAdvisorContactTx(tx, now, ArchiveAdvisorContactRequest{
		ID:               "attorney-chen",
		EffectiveAt:      "2026-06-05",
		ExpectedRevision: advisorEnv.Revision,
		ActorEntityID:    "alex",
		ProposalID:       "prop-overlay-1",
	}); err != nil || env.Revision != "2" || env.Status != EnvelopeStatusTombstoned {
		t.Fatalf("archiveAdvisorContactTx: %+v, %v", env, err)
	} else {
		revs["advisor:attorney-chen:archive"] = env.Revision
	}

	if env, err := archiveDocumentRefTx(tx, now, ArchiveDocumentRefRequest{
		ID:               "doc-life-dec",
		EffectiveAt:      "2026-06-05",
		ExpectedRevision: docPolicyEnv.Revision,
		ActorEntityID:    "alex",
		ProposalID:       "prop-overlay-1",
	}); err != nil || env.Revision != "2" || env.Status != EnvelopeStatusTombstoned {
		t.Fatalf("archiveDocumentRefTx(doc-life-dec): %+v, %v", env, err)
	} else {
		revs["doc:doc-life-dec:archive"] = env.Revision
	}

	if env, err := archiveDocumentRefTx(tx, now, ArchiveDocumentRefRequest{
		ID:               "doc-trust-2026",
		EffectiveAt:      "2026-06-05",
		ExpectedRevision: docTrustEnv.Revision,
		ActorEntityID:    "alex",
		ProposalID:       "prop-overlay-1",
	}); err != nil || env.Revision != "2" || env.Status != EnvelopeStatusTombstoned {
		t.Fatalf("archiveDocumentRefTx(doc-trust-2026): %+v, %v", env, err)
	} else {
		revs["doc:doc-trust-2026:archive"] = env.Revision
	}

	if env, err := archiveOwnershipEdgeTx(tx, now, ArchiveOwnershipEdgeRequest{
		AssetRef:         "account:ira-1",
		EffectiveAt:      "2026-06-05",
		ExpectedRevision: edgeEnv.Revision,
		ActorEntityID:    "alex",
		ProposalID:       "prop-overlay-1",
	}); err != nil || env.Revision != "2" || env.Status != EnvelopeStatusTombstoned {
		t.Fatalf("archiveOwnershipEdgeTx: %+v, %v", env, err)
	} else {
		revs["edge:account:ira-1:archive"] = env.Revision
	}

	if env, err := archiveEstateInstrumentTx(tx, now, ArchiveEstateInstrumentRequest{
		ID:               "oak-trust-doc",
		EffectiveAt:      "2026-06-05",
		ExpectedRevision: instEnv.Revision,
		ActorEntityID:    "alex",
		ProposalID:       "prop-overlay-1",
	}); err != nil || env.Revision != "2" || env.Status != EnvelopeStatusTombstoned {
		t.Fatalf("archiveEstateInstrumentTx: %+v, %v", env, err)
	} else {
		revs["instrument:oak-trust-doc:archive"] = env.Revision
	}

	// Now that all referencing instruments, edges, and policies are archived, alex can be archived!
	if env, err := archiveHouseholdEntityTx(tx, now, ArchiveHouseholdEntityRequest{
		ID:               "alex",
		EffectiveAt:      "2026-06-05",
		ExpectedRevision: alexEnv.Revision,
		ActorEntityID:    "base-person",
		ProposalID:       "prop-overlay-1",
	}); err != nil || env.Revision != "2" || env.Status != EnvelopeStatusTombstoned {
		t.Fatalf("archiveHouseholdEntityTx(alex): %+v, %v", env, err)
	} else {
		revs["entity:alex:archive"] = env.Revision
	}

	return revs
}

func TestOverlayIntraBatchC1C5SaveAndArchiveChains(t *testing.T) {
	ctx := t.Context()
	now := time.Date(2026, 6, 15, 14, 30, 0, 123456789, time.UTC)

	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			st, dbPath := openOverlayTestStore(t, backend)
			seedOverlayBaseHousehold(t, ctx, st)

			beforeDigest := stateDigest(t, ctx, st)
			var beforeHash string
			if dbPath != "" {
				if err := st.Close(); err != nil {
					t.Fatalf("close before hash: %v", err)
				}
				beforeHash = sha256File(t, dbPath)
				var err error
				st, err = storage.OpenStore(ctx, dbPath)
				if err != nil {
					t.Fatalf("reopen sqlite: %v", err)
				}
				t.Cleanup(func() { _ = st.Close() })
			}

			// Execute all 16 C1-C5 save*Tx/archive*Tx helpers inside a read-only View using overlayReaderWriter.
			var dryRunRevs map[string]Revision
			if err := st.View(ctx, func(r household.Reader) error {
				ov := newOverlayReaderWriter(r)
				dryRunRevs = runC1C5IntraBatchSequence(t, ov, now)
				return nil
			}); err != nil {
				t.Fatalf("View dry-run: %v", err)
			}

			// Underlying store MUST be completely untouched.
			afterDigest := stateDigest(t, ctx, st)
			if afterDigest != beforeDigest {
				t.Fatalf("overlay dry-run mutated store digest: before=%s after=%s", beforeDigest, afterDigest)
			}

			h, err := WithStore(st)
			if err != nil {
				t.Fatalf("WithStore: %v", err)
			}
			if _, err := h.GetHouseholdEntity(ctx, "alex"); !errors.Is(err, ErrNotFound) {
				t.Fatalf("backing store unexpectedly persisted alex: %v", err)
			}
			if _, err := h.GetHouseholdEntity(ctx, "jordan"); !errors.Is(err, ErrNotFound) {
				t.Fatalf("backing store unexpectedly persisted jordan: %v", err)
			}
			if _, err := h.GetHouseholdMandate(ctx, GetHouseholdMandateRequest{}); !errors.Is(err, ErrNotFound) {
				t.Fatalf("backing store unexpectedly persisted mandate: %v", err)
			}
			if env, err := h.GetHouseholdEntity(ctx, "base-person"); err != nil || env.Payload.ID != "base-person" {
				t.Fatalf("backing store lost base-person: %+v, %v", env, err)
			}

			if dbPath != "" {
				if err := st.Close(); err != nil {
					t.Fatalf("close after dry-run: %v", err)
				}
				afterHash := sha256File(t, dbPath)
				if afterHash != beforeHash {
					t.Fatalf("sqlite DB file changed after overlay dry-run: before=%s after=%s", beforeHash, afterHash)
				}
				// Reopen for atomic commit parity check below.
				st, err = storage.OpenStore(ctx, dbPath)
				if err != nil {
					t.Fatalf("reopen sqlite for commit parity: %v", err)
				}
				t.Cleanup(func() { _ = st.Close() })
			}

			// Execute the EXACT same sequence against a real Update tx and verify parity.
			var commitRevs map[string]Revision
			if err := st.Update(ctx, func(w household.Writer) error {
				commitRevs = runC1C5IntraBatchSequence(t, w, now)
				return nil
			}); err != nil {
				t.Fatalf("Update atomic commit: %v", err)
			}
			if len(commitRevs) != len(dryRunRevs) {
				t.Fatalf("dry-run rev count %d != commit rev count %d", len(dryRunRevs), len(commitRevs))
			}
			for k, want := range dryRunRevs {
				if got := commitRevs[k]; got != want {
					t.Fatalf("revision mismatch for %s: dryRun=%q commit=%q", k, want, got)
				}
			}

			// Verify committed state persisted in the real store.
			h2, err := WithStore(st)
			if err != nil {
				t.Fatalf("WithStore after commit: %v", err)
			}
			if env, err := h2.GetHouseholdEntity(ctx, "jordan"); err != nil || env.Revision != "1" {
				t.Fatalf("committed jordan = %+v, %v", env, err)
			}
			if env, err := h2.GetHouseholdMandate(ctx, GetHouseholdMandateRequest{}); err != nil || env.Revision != "4" {
				t.Fatalf("committed mandate = %+v, %v", env, err)
			}
			if _, err := h2.GetHouseholdEntity(ctx, "alex"); !errors.Is(err, ErrNotFound) {
				t.Fatalf("archived alex should be ErrNotFound after commit, got %v", err)
			}
		})
	}
}

func TestOverlayTxHelpersNilWriterAndTimestampNormalization(t *testing.T) {
	now := time.Date(2026, 7, 1, 10, 0, 0, 0, time.FixedZone("EST", -5*3600))
	wantUTC := "2026-07-01T15:00:00Z"

	// All 16 helpers must fail closed with ErrInvalidInput when tx == nil.
	nilChecks := []struct {
		name string
		err  error
	}{
		{"saveHouseholdEntityTx", func() error { _, err := saveHouseholdEntityTx(nil, now, SaveHouseholdEntityRequest{}); return err }()},
		{"archiveHouseholdEntityTx", func() error {
			_, err := archiveHouseholdEntityTx(nil, now, ArchiveHouseholdEntityRequest{})
			return err
		}()},
		{"saveEstateInstrumentTx", func() error { _, err := saveEstateInstrumentTx(nil, now, SaveEstateInstrumentRequest{}); return err }()},
		{"archiveEstateInstrumentTx", func() error {
			_, err := archiveEstateInstrumentTx(nil, now, ArchiveEstateInstrumentRequest{})
			return err
		}()},
		{"saveOwnershipEdgeTx", func() error { _, err := saveOwnershipEdgeTx(nil, now, SaveOwnershipEdgeRequest{}); return err }()},
		{"archiveOwnershipEdgeTx", func() error { _, err := archiveOwnershipEdgeTx(nil, now, ArchiveOwnershipEdgeRequest{}); return err }()},
		{"saveDocumentRefTx", func() error { _, err := saveDocumentRefTx(nil, now, SaveDocumentRefRequest{}); return err }()},
		{"archiveDocumentRefTx", func() error { _, err := archiveDocumentRefTx(nil, now, ArchiveDocumentRefRequest{}); return err }()},
		{"saveAdvisorContactTx", func() error { _, err := saveAdvisorContactTx(nil, now, SaveAdvisorContactRequest{}); return err }()},
		{"archiveAdvisorContactTx", func() error { _, err := archiveAdvisorContactTx(nil, now, ArchiveAdvisorContactRequest{}); return err }()},
		{"saveOtherAssetTx", func() error { _, err := saveOtherAssetTx(nil, now, SaveOtherAssetRequest{}); return err }()},
		{"archiveOtherAssetTx", func() error { _, err := archiveOtherAssetTx(nil, now, ArchiveOtherAssetRequest{}); return err }()},
		{"saveInsurancePolicyTx", func() error { _, err := saveInsurancePolicyTx(nil, now, SaveInsurancePolicyRequest{}); return err }()},
		{"archiveInsurancePolicyTx", func() error {
			_, err := archiveInsurancePolicyTx(nil, now, ArchiveInsurancePolicyRequest{})
			return err
		}()},
		{"saveHouseholdMandateTx", func() error { _, err := saveHouseholdMandateTx(nil, now, SaveHouseholdMandateRequest{}); return err }()},
		{"archiveHouseholdMandateTx", func() error {
			_, err := archiveHouseholdMandateTx(nil, now, ArchiveHouseholdMandateRequest{})
			return err
		}()},
	}
	for _, tc := range nilChecks {
		if !errors.Is(tc.err, ErrInvalidInput) {
			t.Errorf("%s(nil) err = %v, want ErrInvalidInput", tc.name, tc.err)
		}
	}

	// Non-UTC timestamp is normalized to UTC; zero timestamp defaults to current UTC time.
	ov := newOverlayReaderWriter(nil)
	envNonUTC, err := saveHouseholdEntityTx(ov, now, SaveHouseholdEntityRequest{
		Payload: HouseholdEntity{
			ID:          "tz-check",
			Kind:        HouseholdEntityPerson,
			DisplayName: "TZ Check",
		},
		EffectiveAt: "2026-07-01",
	})
	if err != nil {
		t.Fatalf("saveHouseholdEntityTx(non-UTC): %v", err)
	}
	if envNonUTC.RecordedAt != wantUTC {
		t.Fatalf("RecordedAt = %q, want %q", envNonUTC.RecordedAt, wantUTC)
	}

	before := time.Now().UTC().Add(-time.Second)
	envZero, err := saveHouseholdEntityTx(ov, time.Time{}, SaveHouseholdEntityRequest{
		Payload: HouseholdEntity{
			ID:          "zero-now-check",
			Kind:        HouseholdEntityPerson,
			DisplayName: "Zero Now",
		},
		EffectiveAt: "2026-07-01",
	})
	after := time.Now().UTC().Add(time.Second)
	if err != nil {
		t.Fatalf("saveHouseholdEntityTx(zero now): %v", err)
	}
	parsed, err := time.Parse(time.RFC3339Nano, envZero.RecordedAt)
	if err != nil {
		t.Fatalf("parse RecordedAt %q: %v", envZero.RecordedAt, err)
	}
	if parsed.Before(before) || parsed.After(after) {
		t.Fatalf("zero now RecordedAt = %v outside [%v, %v]", parsed, before, after)
	}
}
