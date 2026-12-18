package planning_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/internal/storage"
	"github.com/KameronKales/planfi-cli/planning"
)

func openOtherAssetTestHousehold(t *testing.T, backend string) (*planning.Household, household.Store) {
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
		path := filepath.Join(t.TempDir(), "other-assets.sqlite")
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

func otherAssetUSDPtr(cents int64) *planning.USD {
	v := planning.USDFromCents(cents)
	return &v
}

func seedOtherAssetDoc(t *testing.T, h *planning.Household, id string) planning.VersionedEnvelope[planning.DocumentRef] {
	t.Helper()
	env, err := h.SaveDocumentRef(t.Context(), planning.SaveDocumentRefRequest{
		Payload: planning.DocumentRef{
			ID:            id,
			Kind:          planning.DocumentKindStatement,
			Title:         "Supporting Document " + id,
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

func TestOtherAssetCRUDLifecycleConcurrencyAndDocRefValidation(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			h, st := openOtherAssetTestHousehold(t, backend)

			// 1. Empty listing returns non-nil [] (JSON "[]"), missing/invalid Get fail cleanly.
			emptyList, err := h.ListOtherAssets(ctx, planning.ListOtherAssetsRequest{})
			if err != nil || emptyList == nil || len(emptyList) != 0 {
				t.Fatalf("empty ListOtherAssets = (%#v, %v)", emptyList, err)
			}
			if raw, err := json.Marshal(emptyList); err != nil || string(raw) != "[]" {
				t.Fatalf("empty ListOtherAssets JSON = %q (%v)", string(raw), err)
			}
			if _, err := h.GetOtherAsset(ctx, "missing-asset"); !errors.Is(err, planning.ErrNotFound) {
				t.Fatalf("GetOtherAsset(missing) err = %v, want ErrNotFound", err)
			}
			if _, err := h.GetOtherAsset(ctx, "BAD ID"); !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("GetOtherAsset(invalid) err = %v, want ErrInvalidInput", err)
			} else {
				assertOwnershipInvalidPointer(t, err, "/id")
			}
			if _, err := h.ListOtherAssets(ctx, planning.ListOtherAssetsRequest{Kind: "invalid"}); !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("ListOtherAssets(invalid kind) err = %v, want ErrInvalidInput", err)
			} else {
				assertOwnershipInvalidPointer(t, err, "/kind")
			}

			// 2. Seed two active C2 DocumentRefs.
			docA := seedOtherAssetDoc(t, h, "doc-a")
			seedOtherAssetDoc(t, h, "doc-b")

			// Missing DocumentRef ID fails atomically with caller's unsorted input index and writes 0 rows/revisions.
			_, err = h.SaveOtherAsset(ctx, planning.SaveOtherAssetRequest{
				Payload: planning.OtherAsset{
					ID:             "llc-1",
					Kind:           planning.OtherAssetPrivateBusiness,
					Name:           "Cedar Holdings LLC",
					ValuationUSD:   otherAssetUSDPtr(2500007),
					ValuedAsOf:     "2026-03-01",
					DocumentRefIDs: []string{"doc-b", "doc-missing", "doc-a"},
				},
				EffectiveAt: "2026-03-01",
			})
			assertOwnershipInvalidPointer(t, err, "/payload/documentRefIds/1")
			if n := countCollectionRows(t, st, "v1/otherasset"); n != 0 {
				t.Fatalf("v1/otherasset count after missing docRef = %d, want 0", n)
			}
			if n := countCollectionRows(t, st, "v1/otherassetrev"); n != 0 {
				t.Fatalf("v1/otherassetrev count after missing docRef = %d, want 0", n)
			}

			// 3. Create with unsorted DocumentRefIDs and surrounding spaces in Name -> normalized on persist.
			rev1, err := h.SaveOtherAsset(ctx, planning.SaveOtherAssetRequest{
				Payload: planning.OtherAsset{
					ID:             "llc-1",
					Kind:           planning.OtherAssetPrivateBusiness,
					Name:           "  Cedar Holdings LLC  ",
					ValuationUSD:   otherAssetUSDPtr(2500007),
					ValuedAsOf:     "2026-03-01",
					CostBasisUSD:   otherAssetUSDPtr(1000000),
					CustodyNote:    "Operating agreement in vault binder",
					DocumentRefIDs: []string{"doc-b", "doc-a"},
				},
				EffectiveAt:   "2026-03-01",
				ActorEntityID: "entity:alex",
				SourceDocID:   "doc:doc-a",
				ProposalID:    "prop-1",
			})
			if err != nil {
				t.Fatalf("SaveOtherAsset(create): %v", err)
			}
			if rev1.SchemaVersion != 1 || rev1.Revision != "1" || rev1.Status != planning.EnvelopeStatusActive {
				t.Fatalf("rev1 envelope = %+v", rev1)
			}
			if rev1.Payload.Name != "Cedar Holdings LLC" || !reflect.DeepEqual(rev1.Payload.DocumentRefIDs, []string{"doc-a", "doc-b"}) {
				t.Fatalf("rev1 normalized payload = %+v", rev1.Payload)
			}

			// Duplicate create without expectedRevision -> ErrAlreadyExists, 0 revisions appended.
			if _, err := h.SaveOtherAsset(ctx, planning.SaveOtherAssetRequest{
				Payload: planning.OtherAsset{
					ID:   "llc-1",
					Kind: planning.OtherAssetPrivateBusiness,
					Name: "Duplicate LLC",
				},
				EffectiveAt: "2026-03-02",
			}); !errors.Is(err, planning.ErrAlreadyExists) {
				t.Fatalf("duplicate create err = %v, want ErrAlreadyExists", err)
			}
			if n := countCollectionRows(t, st, "v1/otherassetrev", "llc-1"); n != 1 {
				t.Fatalf("revisions after duplicate create = %d, want 1", n)
			}

			// 4. Guarded no-op returns exact current envelope without appending a revision.
			noopEnv, err := h.SaveOtherAsset(ctx, planning.SaveOtherAssetRequest{
				Payload: planning.OtherAsset{
					ID:             "llc-1",
					Kind:           planning.OtherAssetPrivateBusiness,
					Name:           "Cedar Holdings LLC",
					ValuationUSD:   otherAssetUSDPtr(2500007),
					ValuedAsOf:     "2026-03-01",
					CostBasisUSD:   otherAssetUSDPtr(1000000),
					CustodyNote:    "Operating agreement in vault binder",
					DocumentRefIDs: []string{"doc-b", "doc-a"}, // unsorted input canonicalizes identically
				},
				EffectiveAt:      "2026-03-01",
				ExpectedRevision: rev1.Revision,
				ActorEntityID:    "entity:alex",
				SourceDocID:      "doc:doc-a",
				ProposalID:       "prop-1",
			})
			if err != nil {
				t.Fatalf("SaveOtherAsset(no-op): %v", err)
			}
			if !reflect.DeepEqual(noopEnv, rev1) {
				t.Fatalf("guarded no-op returned %+v, want exact %+v", noopEnv, rev1)
			}
			if n := countCollectionRows(t, st, "v1/otherassetrev", "llc-1"); n != 1 {
				t.Fatalf("revisions after guarded no-op = %d, want 1", n)
			}

			// 5. Update with stale expectedRevision -> ErrRevisionConflict, 0 revisions appended.
			if _, err := h.SaveOtherAsset(ctx, planning.SaveOtherAssetRequest{
				Payload: planning.OtherAsset{
					ID:           "llc-1",
					Kind:         planning.OtherAssetPrivateBusiness,
					Name:         "Cedar Holdings LLC",
					ValuationUSD: otherAssetUSDPtr(2600000),
					ValuedAsOf:   "2026-04-01",
				},
				EffectiveAt:      "2026-04-01",
				ExpectedRevision: "9",
			}); !errors.Is(err, planning.ErrRevisionConflict) {
				t.Fatalf("stale update err = %v, want ErrRevisionConflict", err)
			}
			if n := countCollectionRows(t, st, "v1/otherassetrev", "llc-1"); n != 1 {
				t.Fatalf("revisions after stale update = %d, want 1", n)
			}

			// Update on nonexistent ID with expectedRevision -> ErrNotFound, 0 rows written.
			if _, err := h.SaveOtherAsset(ctx, planning.SaveOtherAssetRequest{
				Payload: planning.OtherAsset{
					ID:   "ghost-asset",
					Kind: planning.OtherAssetVehicle,
					Name: "Ghost",
				},
				EffectiveAt:      "2026-04-01",
				ExpectedRevision: "1",
			}); !errors.Is(err, planning.ErrNotFound) {
				t.Fatalf("update missing ID err = %v, want ErrNotFound", err)
			}

			// 6. Concurrent edit conflict on revision "1": one succeeds at rev "2", one fails with ErrRevisionConflict, total revs == 2.
			var wg sync.WaitGroup
			results := make([]planning.VersionedEnvelope[planning.OtherAsset], 2)
			errs := make([]error, 2)
			start := make(chan struct{})
			for i, val := range []int64{2600000, 2700000} {
				wg.Add(1)
				go func(idx int, cents int64) {
					defer wg.Done()
					<-start
					results[idx], errs[idx] = h.SaveOtherAsset(ctx, planning.SaveOtherAssetRequest{
						Payload: planning.OtherAsset{
							ID:             "llc-1",
							Kind:           planning.OtherAssetPrivateBusiness,
							Name:           "Cedar Holdings LLC",
							ValuationUSD:   otherAssetUSDPtr(cents),
							ValuedAsOf:     "2026-04-01",
							CostBasisUSD:   otherAssetUSDPtr(1000000),
							DocumentRefIDs: []string{"doc-a", "doc-b"},
						},
						EffectiveAt:      "2026-04-01",
						ExpectedRevision: rev1.Revision,
					})
				}(i, val)
			}
			close(start)
			wg.Wait()

			var winners, conflicts int
			var rev2 planning.VersionedEnvelope[planning.OtherAsset]
			for i := range 2 {
				switch {
				case errs[i] == nil:
					winners++
					rev2 = results[i]
				case errors.Is(errs[i], planning.ErrRevisionConflict):
					conflicts++
				default:
					t.Fatalf("concurrent update[%d] unexpected err = %v", i, errs[i])
				}
			}
			if winners != 1 || conflicts != 1 || rev2.Revision != "2" {
				t.Fatalf("concurrent edits: winners=%d conflicts=%d rev2=%+v errs=%v", winners, conflicts, rev2, errs)
			}
			if n := countCollectionRows(t, st, "v1/otherassetrev", "llc-1"); n != 2 {
				t.Fatalf("revisions after concurrent edits = %d, want 2", n)
			}

			// 7. Archived DocumentRef: retained on existing asset & history, rejected on any new write.
			if _, err := h.ArchiveDocumentRef(ctx, planning.ArchiveDocumentRefRequest{
				ID:               "doc-a",
				EffectiveAt:      "2026-04-10",
				ExpectedRevision: docA.Revision,
			}); err != nil {
				t.Fatalf("ArchiveDocumentRef(doc-a): %v", err)
			}
			gotAfterDocArch, err := h.GetOtherAsset(ctx, "llc-1")
			if err != nil {
				t.Fatalf("GetOtherAsset after doc archive: %v", err)
			}
			if !reflect.DeepEqual(gotAfterDocArch.Payload.DocumentRefIDs, []string{"doc-a", "doc-b"}) {
				t.Fatalf("existing asset lost historical documentRefIds: %+v", gotAfterDocArch.Payload.DocumentRefIDs)
			}
			// New create referencing archived doc-a fails closed with 0 rows written.
			_, err = h.SaveOtherAsset(ctx, planning.SaveOtherAssetRequest{
				Payload: planning.OtherAsset{
					ID:             "car-1",
					Kind:           planning.OtherAssetVehicle,
					Name:           "Family Wagon",
					DocumentRefIDs: []string{"doc-a"},
				},
				EffectiveAt: "2026-04-11",
			})
			assertOwnershipInvalidPointer(t, err, "/payload/documentRefIds/0")
			if n := countCollectionRows(t, st, "v1/otherasset", "car-1"); n != 0 {
				t.Fatalf("car-1 should not be persisted when referencing archived doc-a")
			}
			// Update on llc-1 still referencing archived doc-a fails closed with 0 revisions appended.
			_, err = h.SaveOtherAsset(ctx, planning.SaveOtherAssetRequest{
				Payload: planning.OtherAsset{
					ID:             "llc-1",
					Kind:           planning.OtherAssetPrivateBusiness,
					Name:           "Cedar Holdings LLC Updated",
					ValuationUSD:   otherAssetUSDPtr(2800000),
					ValuedAsOf:     "2026-04-12",
					DocumentRefIDs: []string{"doc-b", "doc-a"},
				},
				EffectiveAt:      "2026-04-12",
				ExpectedRevision: rev2.Revision,
			})
			assertOwnershipInvalidPointer(t, err, "/payload/documentRefIds/1")
			if n := countCollectionRows(t, st, "v1/otherassetrev", "llc-1"); n != 2 {
				t.Fatalf("revisions after archived docRef update rejection = %d, want 2", n)
			}
			// Updating llc-1 keeping only active doc-b succeeds at rev "3", while revisions 1 & 2 preserve doc-a.
			rev3, err := h.SaveOtherAsset(ctx, planning.SaveOtherAssetRequest{
				Payload: planning.OtherAsset{
					ID:             "llc-1",
					Kind:           planning.OtherAssetPrivateBusiness,
					Name:           "Cedar Holdings LLC Updated",
					ValuationUSD:   otherAssetUSDPtr(2800000),
					ValuedAsOf:     "2026-04-12",
					DocumentRefIDs: []string{"doc-b"},
				},
				EffectiveAt:      "2026-04-12",
				ExpectedRevision: rev2.Revision,
			})
			if err != nil || rev3.Revision != "3" {
				t.Fatalf("update removing archived docRef = (%+v, %v)", rev3, err)
			}
			hist := readOwnershipRevisions[planning.OtherAsset](t, ctx, st, "v1/otherassetrev", "llc-1")
			if len(hist) != 3 || !reflect.DeepEqual(hist[0].Payload.DocumentRefIDs, []string{"doc-a", "doc-b"}) {
				t.Fatalf("historical revision 1 did not retain doc-a: %+v", hist)
			}

			// 8. ListOtherAssets ordering and kind filter + unvalued-to-$0.00 transition.
			boatRev1, err := h.SaveOtherAsset(ctx, planning.SaveOtherAssetRequest{
				Payload: planning.OtherAsset{
					ID:   "boat-1",
					Kind: planning.OtherAssetBoat,
					Name: "Bay Skiff",
				},
				EffectiveAt: "2026-04-15",
			})
			if err != nil {
				t.Fatalf("SaveOtherAsset(boat-1): %v", err)
			}
			// Transitioning ValuationUSD from nil -> $0.00 must NOT be treated as a no-op.
			boatRev2, err := h.SaveOtherAsset(ctx, planning.SaveOtherAssetRequest{
				Payload: planning.OtherAsset{
					ID:           "boat-1",
					Kind:         planning.OtherAssetBoat,
					Name:         "Bay Skiff",
					ValuationUSD: otherAssetUSDPtr(0),
					ValuedAsOf:   "2026-04-16",
				},
				EffectiveAt:      "2026-04-16",
				ExpectedRevision: boatRev1.Revision,
			})
			if err != nil || boatRev2.Revision != "2" || boatRev2.Payload.ValuationUSD == nil || boatRev2.Payload.ValuationUSD.Cents() != 0 {
				t.Fatalf("nil -> $0.00 update = (%+v, %v)", boatRev2, err)
			}

			allAssets, err := h.ListOtherAssets(ctx, planning.ListOtherAssetsRequest{})
			if err != nil || len(allAssets) != 2 || allAssets[0].Payload.ID != "boat-1" || allAssets[1].Payload.ID != "llc-1" {
				t.Fatalf("ListOtherAssets(all) = (%+v, %v)", allAssets, err)
			}
			boatsOnly, err := h.ListOtherAssets(ctx, planning.ListOtherAssetsRequest{Kind: planning.OtherAssetBoat})
			if err != nil || len(boatsOnly) != 1 || boatsOnly[0].Payload.ID != "boat-1" {
				t.Fatalf("ListOtherAssets(boat) = (%+v, %v)", boatsOnly, err)
			}
			notesOnly, err := h.ListOtherAssets(ctx, planning.ListOtherAssetsRequest{Kind: planning.OtherAssetNote})
			if err != nil || notesOnly == nil || len(notesOnly) != 0 {
				t.Fatalf("ListOtherAssets(note empty) = (%#v, %v)", notesOnly, err)
			}

			// 9. ArchiveOtherAsset: stale rev conflict, valid tombstone, ID reservation, history preservation.
			if _, err := h.ArchiveOtherAsset(ctx, planning.ArchiveOtherAssetRequest{
				ID:               "llc-1",
				EffectiveAt:      "2026-05-01",
				ExpectedRevision: "1",
			}); !errors.Is(err, planning.ErrRevisionConflict) {
				t.Fatalf("ArchiveOtherAsset(stale) err = %v, want ErrRevisionConflict", err)
			}
			tomb, err := h.ArchiveOtherAsset(ctx, planning.ArchiveOtherAssetRequest{
				ID:               "llc-1",
				EffectiveAt:      "2026-05-01",
				ExpectedRevision: rev3.Revision,
				ActorEntityID:    "entity:alex",
			})
			if err != nil {
				t.Fatalf("ArchiveOtherAsset(llc-1): %v", err)
			}
			if tomb.Status != planning.EnvelopeStatusTombstoned || tomb.Revision != "4" || tomb.Payload.ID != "llc-1" {
				t.Fatalf("tombstone envelope = %+v", tomb)
			}
			if _, err := h.GetOtherAsset(ctx, "llc-1"); !errors.Is(err, planning.ErrNotFound) {
				t.Fatalf("GetOtherAsset(archived) err = %v, want ErrNotFound", err)
			}
			remaining, err := h.ListOtherAssets(ctx, planning.ListOtherAssetsRequest{})
			if err != nil || len(remaining) != 1 || remaining[0].Payload.ID != "boat-1" {
				t.Fatalf("ListOtherAssets after archive = (%+v, %v)", remaining, err)
			}
			if n := countCollectionRows(t, st, "v1/otherasset", "llc-1"); n != 0 {
				t.Fatalf("v1/otherasset still has archived row: %d", n)
			}
			if n := countCollectionRows(t, st, "v1/otherassetrev", "llc-1"); n != 4 {
				t.Fatalf("v1/otherassetrev count after archive = %d, want 4", n)
			}
			// Reserved ID cannot be recreated, updated, or archived again.
			if _, err := h.SaveOtherAsset(ctx, planning.SaveOtherAssetRequest{
				Payload:     planning.OtherAsset{ID: "llc-1", Kind: planning.OtherAssetPrivateBusiness, Name: "Reused"},
				EffectiveAt: "2026-05-02",
			}); !errors.Is(err, planning.ErrAlreadyExists) {
				t.Fatalf("recreate archived ID err = %v, want ErrAlreadyExists", err)
			}
			if _, err := h.SaveOtherAsset(ctx, planning.SaveOtherAssetRequest{
				Payload:          planning.OtherAsset{ID: "llc-1", Kind: planning.OtherAssetPrivateBusiness, Name: "Revived"},
				EffectiveAt:      "2026-05-02",
				ExpectedRevision: "4",
			}); !errors.Is(err, planning.ErrNotFound) {
				t.Fatalf("update archived ID err = %v, want ErrNotFound", err)
			}
			if _, err := h.ArchiveOtherAsset(ctx, planning.ArchiveOtherAssetRequest{
				ID:               "llc-1",
				EffectiveAt:      "2026-05-02",
				ExpectedRevision: "4",
			}); !errors.Is(err, planning.ErrNotFound) {
				t.Fatalf("double archive err = %v, want ErrNotFound", err)
			}

			assertStoreClean(t, ctx, st)
		})
	}
}

func TestOtherAssetCaseF2AtomicSecretRejection(t *testing.T) {
	const (
		bip39Phrase = "abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon about"
		hexPrivKey  = "0x0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
		xprvKey     = "xprv9s21ZrQH143K3QTDL4LXw2F7HEK3wJUD2nW2nRk4stbPy6cq3jPPqjiChkVvvNKmPGJxWUtg6LnF5kejMRNNU3TGtRBeJgk33yuGBxrMPHi"
		pemBlock    = "-----BEGIN PRIVATE KEY-----\nMIIEvQIBADANBgkqhkiG9w0BAQEFAASCBKcwggSjAgEAAoIBAQ==\n-----END PRIVATE KEY-----"
	)

	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			h, st := openOtherAssetTestHousehold(t, backend)

			// (a) Benign custody note succeeds at rev "1".
			benign, err := h.SaveOtherAsset(ctx, planning.SaveOtherAssetRequest{
				Payload: planning.OtherAsset{
					ID:           "cold-wallet",
					Kind:         planning.OtherAssetCryptoCustody,
					Name:         "Family Multisig Metadata",
					ValuationUSD: otherAssetUSDPtr(1500000),
					ValuedAsOf:   "2026-06-01",
					CustodyNote:  "2-of-3 hardware signers: vault binder + bank safe deposit box",
				},
				EffectiveAt: "2026-06-01",
			})
			if err != nil || benign.Revision != "1" {
				t.Fatalf("benign crypto_custody save = (%+v, %v)", benign, err)
			}

			// (b) & (c) Secret material in custodyNote or name fails closed before any DB write with sanitized message.
			secretCases := []struct {
				name       string
				asset      planning.OtherAsset
				wantPtr    string
				noEchoText []string
			}{
				{
					name: "bip39_12_word_in_custody_note",
					asset: planning.OtherAsset{
						ID:          "bad-bip39",
						Kind:        planning.OtherAssetCryptoCustody,
						Name:        "Hardware Wallet",
						CustodyNote: "Backup words: " + bip39Phrase,
					},
					wantPtr:    "/payload/custodyNote",
					noEchoText: []string{"abandon", "about"},
				},
				{
					name: "bip39_12_word_in_name",
					asset: planning.OtherAsset{
						ID:   "bad-bip39-name",
						Kind: planning.OtherAssetCryptoCustody,
						Name: bip39Phrase,
					},
					wantPtr:    "/payload/name",
					noEchoText: []string{"abandon", "about"},
				},
				{
					name: "hex_private_key",
					asset: planning.OtherAsset{
						ID:          "bad-hex",
						Kind:        planning.OtherAssetCryptoCustody,
						Name:        "Hot Wallet",
						CustodyNote: "key=" + hexPrivKey,
					},
					wantPtr:    "/payload/custodyNote",
					noEchoText: []string{"0123456789abcdef"},
				},
				{
					name: "xprv_extended_key",
					asset: planning.OtherAsset{
						ID:          "bad-xprv",
						Kind:        planning.OtherAssetCryptoCustody,
						Name:        "HD Root",
						CustodyNote: "root " + xprvKey,
					},
					wantPtr:    "/payload/custodyNote",
					noEchoText: []string{"xprv9s21ZrQH"},
				},
				{
					name: "pem_private_key_block",
					asset: planning.OtherAsset{
						ID:          "bad-pem",
						Kind:        planning.OtherAssetNote,
						Name:        "Promissory Note",
						CustodyNote: pemBlock,
					},
					wantPtr:    "/payload/custodyNote",
					noEchoText: []string{"MIIEvQIBADANBgkqhki"},
				},
			}

			for _, tc := range secretCases {
				t.Run(tc.name, func(t *testing.T) {
					_, err := h.SaveOtherAsset(ctx, planning.SaveOtherAssetRequest{
						Payload:     tc.asset,
						EffectiveAt: "2026-06-02",
					})
					assertOwnershipInvalidPointer(t, err, tc.wantPtr)
					msg := err.Error()
					for _, secret := range tc.noEchoText {
						if strings.Contains(msg, secret) {
							t.Fatalf("error message echoed secret %q: %s", secret, msg)
						}
					}
					if n := countCollectionRows(t, st, "v1/otherasset", tc.asset.ID); n != 0 {
						t.Fatalf("secret rejection wrote %d current rows for %s", n, tc.asset.ID)
					}
					if n := countCollectionRows(t, st, "v1/otherassetrev", tc.asset.ID); n != 0 {
						t.Fatalf("secret rejection wrote %d revision rows for %s", n, tc.asset.ID)
					}
				})
			}

			// Secret update against an existing asset must append 0 revisions.
			_, err = h.SaveOtherAsset(ctx, planning.SaveOtherAssetRequest{
				Payload: planning.OtherAsset{
					ID:          "cold-wallet",
					Kind:        planning.OtherAssetCryptoCustody,
					Name:        "Family Multisig Metadata",
					CustodyNote: hexPrivKey,
				},
				EffectiveAt:      "2026-06-03",
				ExpectedRevision: benign.Revision,
			})
			assertOwnershipInvalidPointer(t, err, "/payload/custodyNote")
			if n := countCollectionRows(t, st, "v1/otherassetrev", "cold-wallet"); n != 1 {
				t.Fatalf("rejected secret update mutated revisions: got %d, want 1", n)
			}

			// Unknown secret field ("seedPhrase") rejected during strict JSON decoding.
			var badReq planning.SaveOtherAssetRequest
			err = json.Unmarshal([]byte(`{"payload":{"id":"bad-json","kind":"crypto_custody","name":"Wallet","seedPhrase":"`+bip39Phrase+`"},"effectiveAt":"2026-06-02"}`), &badReq)
			if !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("unknown seedPhrase JSON err = %v, want ErrInvalidInput", err)
			}

			assertStoreClean(t, ctx, st)
		})
	}
}

func TestOtherAssetCaseF1HouseholdCurrencyReportNetWorthFXAndNonInterference(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			h, st := openOtherAssetTestHousehold(t, backend)

			if _, err := h.SetOpeningCash(ctx, "2026-01-01", planning.USDFromCents(1000000), ""); err != nil {
				t.Fatalf("SetOpeningCash: %v", err)
			}

			// 1. Control: 0 OtherAsset records -> exact $10,000.00 known net worth.
			control, err := h.HouseholdCurrencyReport(ctx, planning.HouseholdCurrencyReportRequest{AsOf: "2026-06-30"})
			if err != nil {
				t.Fatalf("HouseholdCurrencyReport(control): %v", err)
			}
			if control.KnownNetWorth != (planning.CurrencyAmount{Currency: "USD", Amount: "10000.00"}) ||
				control.NetWorth.Status != "known" ||
				control.NetWorth.Value == nil ||
				control.NetWorth.Value.Amount != "10000.00" ||
				control.MissingAccountCount != 0 {
				t.Fatalf("control report = %+v", control)
			}

			// 2. Add llc-1 ($25,000.07, costBasis $10,000.00 excluded) and boat-1 ($0.00 observable zero).
			llcRev1, err := h.SaveOtherAsset(ctx, planning.SaveOtherAssetRequest{
				Payload: planning.OtherAsset{
					ID:           "llc-1",
					Kind:         planning.OtherAssetPrivateBusiness,
					Name:         "Cedar Holdings LLC",
					ValuationUSD: otherAssetUSDPtr(2500007),
					ValuedAsOf:   "2026-03-01",
					CostBasisUSD: otherAssetUSDPtr(1000000),
				},
				EffectiveAt: "2026-03-01",
			})
			if err != nil {
				t.Fatalf("SaveOtherAsset(llc-1): %v", err)
			}
			boatRev1, err := h.SaveOtherAsset(ctx, planning.SaveOtherAssetRequest{
				Payload: planning.OtherAsset{
					ID:           "boat-1",
					Kind:         planning.OtherAssetBoat,
					Name:         "Bay Skiff",
					ValuationUSD: otherAssetUSDPtr(0),
					ValuedAsOf:   "2026-04-01",
				},
				EffectiveAt: "2026-04-01",
			})
			if err != nil {
				t.Fatalf("SaveOtherAsset(boat-1): %v", err)
			}

			// On 2026-06-30: $10,000.00 + $25,000.07 + $0.00 = $35,000.07 known; costBasisUsd excluded.
			withValued, err := h.HouseholdCurrencyReport(ctx, planning.HouseholdCurrencyReportRequest{AsOf: "2026-06-30"})
			if err != nil {
				t.Fatalf("HouseholdCurrencyReport(with valued): %v", err)
			}
			if withValued.KnownNetWorth != (planning.CurrencyAmount{Currency: "USD", Amount: "35000.07"}) ||
				withValued.NetWorth.Status != "known" ||
				withValued.NetWorth.Value == nil ||
				withValued.NetWorth.Value.Amount != "35000.07" ||
				withValued.MissingAccountCount != 0 {
				t.Fatalf("withValued report = %+v", withValued)
			}
			var foundBoat, foundLLC bool
			for _, acct := range withValued.Accounts {
				if acct.Source != "other-asset" {
					continue
				}
				switch acct.ID {
				case "boat-1":
					foundBoat = true
					if acct.Date != "2026-04-01" ||
						acct.Native == nil || *acct.Native != (planning.CurrencyAmount{Currency: "USD", Amount: "0.00"}) ||
						acct.Reported.Status != "known" || acct.Reported.Value == nil || acct.Reported.Value.Amount != "0.00" {
						t.Fatalf("boat-1 observable $0.00 row = %+v", acct)
					}
				case "llc-1":
					foundLLC = true
					if acct.Date != "2026-03-01" ||
						acct.Native == nil || *acct.Native != (planning.CurrencyAmount{Currency: "USD", Amount: "25000.07"}) ||
						acct.Reported.Status != "known" || acct.Reported.Value == nil || acct.Reported.Value.Amount != "25000.07" {
						t.Fatalf("llc-1 row = %+v", acct)
					}
				}
			}
			if !foundBoat || !foundLLC {
				t.Fatalf("missing other-asset rows in %+v", withValued.Accounts)
			}

			// Bi-temporal: on 2026-02-28 (before llc-1 & boat-1 effectiveAt), exact 0-cent delta vs control ($10,000.00).
			beforeEff, err := h.HouseholdCurrencyReport(ctx, planning.HouseholdCurrencyReportRequest{AsOf: "2026-02-28"})
			if err != nil {
				t.Fatalf("HouseholdCurrencyReport(2026-02-28): %v", err)
			}
			if beforeEff.KnownNetWorth.Amount != "10000.00" || beforeEff.NetWorth.Status != "known" || beforeEff.MissingAccountCount != 0 || len(beforeEff.Accounts) != 1 {
				t.Fatalf("2026-02-28 report = %+v", beforeEff)
			}

			// 3. Add unvalued note-1 -> missing-valuation, MissingAccountCount == 1, NetWorth unknown (incomplete-inputs), KnownNetWorth == $35,000.07.
			if _, err := h.SaveOtherAsset(ctx, planning.SaveOtherAssetRequest{
				Payload: planning.OtherAsset{
					ID:   "note-1",
					Kind: planning.OtherAssetNote,
					Name: "Family Promissory Note",
				},
				EffectiveAt: "2026-05-01",
			}); err != nil {
				t.Fatalf("SaveOtherAsset(note-1): %v", err)
			}

			withUnvalued, err := h.HouseholdCurrencyReport(ctx, planning.HouseholdCurrencyReportRequest{AsOf: "2026-06-30"})
			if err != nil {
				t.Fatalf("HouseholdCurrencyReport(with unvalued): %v", err)
			}
			if withUnvalued.KnownNetWorth != (planning.CurrencyAmount{Currency: "USD", Amount: "35000.07"}) ||
				withUnvalued.MissingAccountCount != 1 ||
				withUnvalued.NetWorth.Status != "unknown" ||
				withUnvalued.NetWorth.Reason != "incomplete-inputs" ||
				withUnvalued.NetWorth.Value != nil {
				t.Fatalf("withUnvalued report = %+v", withUnvalued)
			}
			var foundNote bool
			for _, acct := range withUnvalued.Accounts {
				if acct.Source == "other-asset" && acct.ID == "note-1" {
					foundNote = true
					if acct.Date != "" || acct.Native != nil || acct.Reported.Status != "unknown" || acct.Reported.Reason != "missing-valuation" {
						t.Fatalf("note-1 row = %+v", acct)
					}
				}
			}
			if !foundNote {
				t.Fatalf("note-1 row missing from %+v", withUnvalued.Accounts)
			}

			// 4. ValuedAsOf > AsOf also emits missing-valuation (no look-ahead valuation leakage).
			if _, err := h.SaveOtherAsset(ctx, planning.SaveOtherAssetRequest{
				Payload: planning.OtherAsset{
					ID:           "future-val",
					Kind:         planning.OtherAssetCollectible,
					Name:         "Appraised Painting",
					ValuationUSD: otherAssetUSDPtr(500000),
					ValuedAsOf:   "2026-07-15",
				},
				EffectiveAt: "2026-05-15",
			}); err != nil {
				t.Fatalf("SaveOtherAsset(future-val): %v", err)
			}
			withFutureVal, err := h.HouseholdCurrencyReport(ctx, planning.HouseholdCurrencyReportRequest{AsOf: "2026-06-30"})
			if err != nil {
				t.Fatalf("HouseholdCurrencyReport(future-val): %v", err)
			}
			if withFutureVal.KnownNetWorth.Amount != "35000.07" || withFutureVal.MissingAccountCount != 2 || withFutureVal.NetWorth.Status != "unknown" {
				t.Fatalf("withFutureVal report = %+v", withFutureVal)
			}
			var foundFutureVal bool
			for _, acct := range withFutureVal.Accounts {
				if acct.Source == "other-asset" && acct.ID == "future-val" {
					foundFutureVal = true
					if acct.Date != "2026-07-15" || acct.Native != nil || acct.Reported.Status != "unknown" || acct.Reported.Reason != "missing-valuation" {
						t.Fatalf("future-val row = %+v", acct)
					}
				}
			}
			if !foundFutureVal {
				t.Fatalf("future-val row missing")
			}

			// 5. Bi-temporal update & archive: later edits/tombstones do not change 2026-06-30, but apply on 2026-07-20.
			if _, err := h.SaveOtherAsset(ctx, planning.SaveOtherAssetRequest{
				Payload: planning.OtherAsset{
					ID:           "llc-1",
					Kind:         planning.OtherAssetPrivateBusiness,
					Name:         "Cedar Holdings LLC",
					ValuationUSD: otherAssetUSDPtr(3000000),
					ValuedAsOf:   "2026-07-05",
				},
				EffectiveAt:      "2026-07-05",
				ExpectedRevision: llcRev1.Revision,
			}); err != nil {
				t.Fatalf("SaveOtherAsset(llc-1 rev2): %v", err)
			}
			if _, err := h.ArchiveOtherAsset(ctx, planning.ArchiveOtherAssetRequest{
				ID:               "boat-1",
				EffectiveAt:      "2026-07-10",
				ExpectedRevision: boatRev1.Revision,
			}); err != nil {
				t.Fatalf("ArchiveOtherAsset(boat-1): %v", err)
			}

			// Re-query 2026-06-30: unchanged ($35,000.07 known, boat-1 still present).
			replayJune, err := h.HouseholdCurrencyReport(ctx, planning.HouseholdCurrencyReportRequest{AsOf: "2026-06-30"})
			if err != nil {
				t.Fatalf("HouseholdCurrencyReport(replay june): %v", err)
			}
			if !reflect.DeepEqual(replayJune, withFutureVal) {
				t.Fatalf("2026-06-30 drifted after July edits:\nbefore=%+v\nafter =%+v", withFutureVal, replayJune)
			}

			// Query 2026-07-20: llc-1=$30,000.00, future-val=$5,000.00, opening=$10,000.00 -> $45,000.00 known; boat-1 tombstoned; note-1 still missing.
			july, err := h.HouseholdCurrencyReport(ctx, planning.HouseholdCurrencyReportRequest{AsOf: "2026-07-20"})
			if err != nil {
				t.Fatalf("HouseholdCurrencyReport(2026-07-20): %v", err)
			}
			if july.KnownNetWorth.Amount != "45000.00" || july.MissingAccountCount != 1 || july.NetWorth.Status != "unknown" {
				t.Fatalf("july report = %+v", july)
			}
			for _, acct := range july.Accounts {
				if acct.Source == "other-asset" && acct.ID == "boat-1" {
					t.Fatalf("tombstoned boat-1 leaked into 2026-07-20 report: %+v", acct)
				}
			}

			// 6. EUR closing FX conversion: 1 USD = 0.90 EUR -> $25,000.07 converts to €22,500.06 via roundHalfAwayFromZero.
			if _, err := h.SetReportingCurrency(ctx, planning.ReportingCurrency{Currency: "EUR"}); err != nil {
				t.Fatalf("SetReportingCurrency(EUR): %v", err)
			}
			if _, err := h.SaveExchangeRates(ctx, planning.SaveExchangeRatesRequest{
				Rates: []planning.StatementQuote{
					{BaseCurrency: "USD", QuoteCurrency: "EUR", Rate: "0.90", Date: "2026-06-30", Source: "ECB"},
				},
			}); err != nil {
				t.Fatalf("SaveExchangeRates: %v", err)
			}
			eurJune, err := h.HouseholdCurrencyReport(ctx, planning.HouseholdCurrencyReportRequest{AsOf: "2026-06-30"})
			if err != nil {
				t.Fatalf("HouseholdCurrencyReport(EUR 2026-06-30): %v", err)
			}
			// Opening $10,000.00 -> €9,000.00; llc-1 $25,000.07 -> €22,500.06; boat-1 $0.00 -> €0.00; KnownNetWorth = €31,500.06.
			if eurJune.Currency != "EUR" ||
				eurJune.KnownNetWorth != (planning.CurrencyAmount{Currency: "EUR", Amount: "31500.06"}) ||
				eurJune.MissingAccountCount != 2 ||
				eurJune.NetWorth.Status != "unknown" ||
				eurJune.NetWorth.Reason != "incomplete-inputs" {
				t.Fatalf("eurJune report = %+v", eurJune)
			}
			for _, acct := range eurJune.Accounts {
				if acct.Source == "other-asset" && acct.ID == "llc-1" {
					if acct.Reported.Status != "known" || acct.Reported.Value == nil || *acct.Reported.Value != (planning.CurrencyAmount{Currency: "EUR", Amount: "22500.06"}) {
						t.Fatalf("llc-1 EUR conversion = %+v, want EUR 22500.06", acct.Reported)
					}
				}
				if acct.Source == "other-asset" && acct.ID == "boat-1" {
					if acct.Reported.Status != "known" || acct.Reported.Value == nil || *acct.Reported.Value != (planning.CurrencyAmount{Currency: "EUR", Amount: "0.00"}) {
						t.Fatalf("boat-1 EUR conversion = %+v, want EUR 0.00", acct.Reported)
					}
				}
			}

			assertStoreClean(t, ctx, st)
		})
	}
}

func TestOtherAssetDisjointnessAndZeroImpactOnInvestReviewAndForecast(t *testing.T) {
	ctx := t.Context()
	h, st := openOtherAssetTestHousehold(t, "memory")

	if _, err := h.SetOpeningCash(ctx, "2026-01-01", planning.USDFromCents(1000000), ""); err != nil {
		t.Fatalf("SetOpeningCash: %v", err)
	}
	seedDocumentNativeTargets(t, h) // adds home (RealEstateProperty), ira-1 ($125,000.00 InvestmentAccount), rsu-1 (EquityGrant)

	plan := loadExamplePlan(t, "plan.json")
	plan.Years = 10
	if _, err := h.CreateScenario(ctx, "base", plan); err != nil {
		t.Fatalf("CreateScenario: %v", err)
	}

	reviewBefore, err := h.Review(ctx, "base", "2026-06-30")
	if err != nil {
		t.Fatalf("Review before: %v", err)
	}
	forecastBefore, err := h.Forecast(ctx, "base", 12)
	if err != nil {
		t.Fatalf("Forecast before: %v", err)
	}
	currencyBefore, err := h.HouseholdCurrencyReport(ctx, planning.HouseholdCurrencyReportRequest{AsOf: "2026-06-30"})
	if err != nil {
		t.Fatalf("HouseholdCurrencyReport before: %v", err)
	}
	// Opening cash $10,000.00 + ira-1 $125,000.00 = $135,000.00 (RealEstateProperty and EquityGrant remain disjoint).
	if currencyBefore.KnownNetWorth.Amount != "135000.00" || currencyBefore.NetWorth.Status != "known" {
		t.Fatalf("currencyBefore = %+v", currencyBefore)
	}

	// Add OtherAsset and verify Invest Review & Forecast have 0-cent delta and HouseholdCurrencyReport adds strictly other-asset.
	if _, err := h.SaveOtherAsset(ctx, planning.SaveOtherAssetRequest{
		Payload: planning.OtherAsset{
			ID:           "llc-1",
			Kind:         planning.OtherAssetPrivateBusiness,
			Name:         "Cedar Holdings LLC",
			ValuationUSD: otherAssetUSDPtr(2500007),
			ValuedAsOf:   "2026-06-01",
		},
		EffectiveAt: "2026-06-01",
	}); err != nil {
		t.Fatalf("SaveOtherAsset: %v", err)
	}

	reviewAfter, err := h.Review(ctx, "base", "2026-06-30")
	if err != nil {
		t.Fatalf("Review after: %v", err)
	}
	forecastAfter, err := h.Forecast(ctx, "base", 12)
	if err != nil {
		t.Fatalf("Forecast after: %v", err)
	}
	rawRevBefore, _ := json.Marshal(reviewBefore)
	rawRevAfter, _ := json.Marshal(reviewAfter)
	if !bytes.Equal(rawRevBefore, rawRevAfter) {
		t.Fatalf("Invest Review mutated after adding OtherAsset:\nbefore=%s\nafter =%s", rawRevBefore, rawRevAfter)
	}
	if !reflect.DeepEqual(forecastBefore, forecastAfter) {
		t.Fatalf("SavedForecast mutated after adding OtherAsset")
	}

	currencyAfter, err := h.HouseholdCurrencyReport(ctx, planning.HouseholdCurrencyReportRequest{AsOf: "2026-06-30"})
	if err != nil {
		t.Fatalf("HouseholdCurrencyReport after: %v", err)
	}
	// Exact sum: $135,000.00 + $25,000.07 = $160,000.07; no double counting of home/ira-1/rsu-1.
	if currencyAfter.KnownNetWorth.Amount != "160000.07" || currencyAfter.NetWorth.Status != "known" || len(currencyAfter.Accounts) != len(currencyBefore.Accounts)+1 {
		t.Fatalf("currencyAfter = %+v", currencyAfter)
	}

	assertStoreClean(t, ctx, st)
}

func TestOtherAssetCaseF6OwnershipAuditParity(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			h, st := openOtherAssetTestHousehold(t, backend)

			// Seed trust entity for verified 10000-bps ownership edge.
			if _, err := h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
				EffectiveAt: "2026-06-01",
				Payload: planning.HouseholdEntity{
					ID:          "elm",
					Kind:        planning.HouseholdEntityTrust,
					DisplayName: "Elm Revocable Trust",
				},
			}); err != nil {
				t.Fatalf("SaveHouseholdEntity(elm): %v", err)
			}

			// 1. Active OtherAsset llc-1 without OwnershipEdge -> missing_ownership_edge for other:llc-1.
			llcRev1, err := h.SaveOtherAsset(ctx, planning.SaveOtherAssetRequest{
				EffectiveAt: "2026-06-01",
				Payload: planning.OtherAsset{
					ID:           "llc-1",
					Kind:         planning.OtherAssetPrivateBusiness,
					Name:         "Cedar Holdings LLC",
					ValuationUSD: otherAssetUSDPtr(2500007),
					ValuedAsOf:   "2026-06-01",
				},
			})
			if err != nil {
				t.Fatalf("SaveOtherAsset(llc-1): %v", err)
			}

			audit1, err := h.AuditHouseholdOwnership(ctx, planning.OwnershipAuditRequest{})
			if err != nil {
				t.Fatalf("AuditHouseholdOwnership(no-edge): %v", err)
			}
			wantMissing := []planning.OwnershipAuditFinding{
				{Ref: "other:llc-1", Code: planning.OwnershipFindingMissingEdge, Path: ""},
			}
			if audit1.Complete || audit1.AssetsReviewed != 1 || !reflect.DeepEqual(audit1.Findings, wantMissing) {
				t.Fatalf("audit1 = %+v, want Complete=false AssetsReviewed=1 Findings=%+v", audit1, wantMissing)
			}

			// 2. Add verified 10000-bps OwnershipEdge for other:llc-1 -> clean!
			trustTitle := planning.OwnershipTitle{Kind: planning.OwnershipTitleTrust, HolderRefs: []planning.AssetRef{"entity:elm"}}
			if _, err := h.SaveOwnershipEdge(ctx, planning.SaveOwnershipEdgeRequest{
				EffectiveAt: "2026-06-01",
				Payload: planning.OwnershipEdge{
					AssetRef:         "other:llc-1",
					CurrentTitling:   trustTitle,
					TargetTitling:    trustTitle,
					FundingStatus:    planning.OwnershipFundingFunded,
					Owners:           []planning.OwnershipShare{{EntityRef: "entity:elm", Bps: 10000}},
					Beneficiaries:    planning.BeneficiaryDesignations{Applicability: planning.BeneficiaryApplicabilityNotApplicable},
					TransferEvidence: planning.TransferEvidenceNone,
					VerifiedAsOf:     "2026-06-01",
				},
			}); err != nil {
				t.Fatalf("SaveOwnershipEdge(other:llc-1): %v", err)
			}

			// Also verify a household-declared external other:declared-art edge remains clean alongside native OtherAsset.
			if _, err := h.SaveOwnershipEdge(ctx, planning.SaveOwnershipEdgeRequest{
				EffectiveAt: "2026-06-01",
				Payload: planning.OwnershipEdge{
					AssetRef:         "other:declared-art",
					CurrentTitling:   trustTitle,
					TargetTitling:    trustTitle,
					FundingStatus:    planning.OwnershipFundingFunded,
					Owners:           []planning.OwnershipShare{{EntityRef: "entity:elm", Bps: 10000}},
					Beneficiaries:    planning.BeneficiaryDesignations{Applicability: planning.BeneficiaryApplicabilityNotApplicable},
					TransferEvidence: planning.TransferEvidenceNone,
					VerifiedAsOf:     "2026-06-01",
				},
			}); err != nil {
				t.Fatalf("SaveOwnershipEdge(other:declared-art): %v", err)
			}

			audit2, err := h.AuditHouseholdOwnership(ctx, planning.OwnershipAuditRequest{})
			if err != nil {
				t.Fatalf("AuditHouseholdOwnership(edged): %v", err)
			}
			if !audit2.Complete || audit2.AssetsReviewed != 2 || len(audit2.Findings) != 0 {
				t.Fatalf("audit2 = %+v, want Complete=true AssetsReviewed=2 Findings=[]", audit2)
			}

			// 3. Archive llc-1 while its OwnershipEdge stays active -> unresolved_asset for other:llc-1.
			if _, err := h.ArchiveOtherAsset(ctx, planning.ArchiveOtherAssetRequest{
				ID:               "llc-1",
				EffectiveAt:      "2026-06-15",
				ExpectedRevision: llcRev1.Revision,
			}); err != nil {
				t.Fatalf("ArchiveOtherAsset(llc-1): %v", err)
			}

			audit3, err := h.AuditHouseholdOwnership(ctx, planning.OwnershipAuditRequest{})
			if err != nil {
				t.Fatalf("AuditHouseholdOwnership(archived-with-edge): %v", err)
			}
			wantUnresolved := []planning.OwnershipAuditFinding{
				{Ref: "other:llc-1", Code: planning.OwnershipFindingUnresolvedAsset, Path: "/assetRef"},
			}
			if audit3.Complete || audit3.AssetsReviewed != 2 || !reflect.DeepEqual(audit3.Findings, wantUnresolved) {
				t.Fatalf("audit3 = %+v, want Complete=false AssetsReviewed=2 Findings=%+v", audit3, wantUnresolved)
			}

			// 4. Archived OtherAsset without edge is excluded from audit scope, and SaveOwnershipEdge rejects archived native OtherAsset.
			carRev1, err := h.SaveOtherAsset(ctx, planning.SaveOtherAssetRequest{
				EffectiveAt: "2026-06-01",
				Payload: planning.OtherAsset{
					ID:   "sold-car",
					Kind: planning.OtherAssetVehicle,
					Name: "Sold Sedan",
				},
			})
			if err != nil {
				t.Fatalf("SaveOtherAsset(sold-car): %v", err)
			}
			if _, err := h.ArchiveOtherAsset(ctx, planning.ArchiveOtherAssetRequest{
				ID:               "sold-car",
				EffectiveAt:      "2026-06-10",
				ExpectedRevision: carRev1.Revision,
			}); err != nil {
				t.Fatalf("ArchiveOtherAsset(sold-car): %v", err)
			}
			audit4, err := h.AuditHouseholdOwnership(ctx, planning.OwnershipAuditRequest{})
			if err != nil {
				t.Fatalf("AuditHouseholdOwnership(archived-no-edge): %v", err)
			}
			if audit4.AssetsReviewed != 2 || !reflect.DeepEqual(audit4.Findings, wantUnresolved) {
				t.Fatalf("archived no-edge asset leaked into audit4: %+v", audit4)
			}
			_, err = h.SaveOwnershipEdge(ctx, planning.SaveOwnershipEdgeRequest{
				EffectiveAt: "2026-06-15",
				Payload: planning.OwnershipEdge{
					AssetRef:         "other:sold-car",
					CurrentTitling:   trustTitle,
					TargetTitling:    trustTitle,
					FundingStatus:    planning.OwnershipFundingFunded,
					Owners:           []planning.OwnershipShare{{EntityRef: "entity:elm", Bps: 10000}},
					Beneficiaries:    planning.BeneficiaryDesignations{Applicability: planning.BeneficiaryApplicabilityNotApplicable},
					TransferEvidence: planning.TransferEvidenceNone,
					VerifiedAsOf:     "2026-06-15",
				},
			})
			assertOwnershipInvalidPointer(t, err, "/payload/assetRef")

			assertStoreClean(t, ctx, st)
		})
	}
}

func TestOtherAssetFailClosedFutureSchemaVersion(t *testing.T) {
	ctx := t.Context()
	h, st := openOtherAssetTestHousehold(t, "memory")

	futureEnv := `{"schemaVersion":99,"revision":"1","status":"active","effectiveAt":"2026-06-01","recordedAt":"2026-06-01T00:00:00Z","payload":{"id":"future-1","kind":"note","name":"Future Asset"}}`
	recBytes, err := json.Marshal(storage.RevisionRecord{Revision: 1, Envelope: futureEnv})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Update(ctx, func(w household.Writer) error {
		if err := w.Put(storage.K("otherasset", "future-1"), recBytes); err != nil {
			return err
		}
		return w.Put(storage.K("otherassetrev", "future-1", storage.FormatRevisionKey(1)), recBytes)
	}); err != nil {
		t.Fatal(err)
	}

	if _, err := h.GetOtherAsset(ctx, "future-1"); !errors.Is(err, planning.ErrUnsupportedSchemaVersion) {
		t.Fatalf("GetOtherAsset(v99) err = %v, want ErrUnsupportedSchemaVersion", err)
	}
	if _, err := h.ListOtherAssets(ctx, planning.ListOtherAssetsRequest{}); !errors.Is(err, planning.ErrUnsupportedSchemaVersion) {
		t.Fatalf("ListOtherAssets(v99) err = %v, want ErrUnsupportedSchemaVersion", err)
	}
	if _, err := h.HouseholdCurrencyReport(ctx, planning.HouseholdCurrencyReportRequest{AsOf: "2026-06-30"}); !errors.Is(err, planning.ErrUnsupportedSchemaVersion) {
		t.Fatalf("HouseholdCurrencyReport(v99) err = %v, want ErrUnsupportedSchemaVersion", err)
	}
	if _, err := h.AuditHouseholdOwnership(ctx, planning.OwnershipAuditRequest{}); !errors.Is(err, planning.ErrUnsupportedSchemaVersion) {
		t.Fatalf("AuditHouseholdOwnership(v99) err = %v, want ErrUnsupportedSchemaVersion", err)
	}
}
