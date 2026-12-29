package continuity

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	engine "github.com/KameronKales/planfi-cli"
	"github.com/KameronKales/planfi-cli/internal/packethtml"
	"github.com/KameronKales/planfi-cli/internal/storage"
	"github.com/KameronKales/planfi-cli/planning"
)

func seedContinuitySource(t *testing.T, target string, cashCents int64, includeMissingDocRef bool) planning.Revision {
	t.Helper()
	h, err := planning.Open(t.Context(), target)
	if err != nil {
		t.Fatalf("planning.Open(%s): %v", target, err)
	}
	defer h.Close()

	cashRev, err := h.SetOpeningCash(t.Context(), "2026-05-01", planning.USDFromCents(cashCents), "")
	if err != nil {
		t.Fatalf("SetOpeningCash: %v", err)
	}
	if _, err := h.SaveInvestmentAccount(t.Context(), planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID:          "acct-brokerage",
			Name:        "Joint Taxable Brokerage",
			Owners:      []string{"Alice", "Bob"},
			Institution: "Vanguard",
			Kind:        "brokerage",
			AsOf:        "2026-06-15",
			Balance:     planning.KnownBalance(planning.USDFromCents(10_000_000)),
		},
	}); err != nil {
		t.Fatalf("SaveInvestmentAccount: %v", err)
	}
	if includeMissingDocRef {
		missingURI := "file:///nonexistent-sentinel-dir-must-not-open/estate-will.pdf"
		if runtime.GOOS == "windows" {
			missingURI = "file:///Z:/nonexistent-sentinel-dir-must-not-open/estate-will.pdf"
		}
		if _, err := h.SaveDocumentRef(t.Context(), planning.SaveDocumentRefRequest{
			Payload: planning.DocumentRef{
				ID:            "doc-will",
				Kind:          planning.DocumentKindWill,
				Title:         "Signed Will",
				URI:           missingURI,
				SHA256:        strings.Repeat("a", 64),
				EffectiveDate: "2026-01-01",
			},
			EffectiveAt: "2026-01-01",
		}); err != nil {
			t.Fatalf("SaveDocumentRef: %v", err)
		}
	}
	return cashRev
}

func seedWorkedCase2HouseholdAt(t *testing.T, target string, cashCents int64) {
	t.Helper()
	h, err := planning.Open(t.Context(), target)
	if err != nil {
		t.Fatalf("planning.Open(%s): %v", target, err)
	}
	defer h.Close()
	ctx := t.Context()

	// Checking: $12,500.00 (or $12,500.01 for Case 2)
	if _, err := h.SetOpeningCash(ctx, "2026-05-01", planning.USDFromCents(cashCents), ""); err != nil {
		t.Fatalf("SetOpeningCash: %v", err)
	}

	// Brokerage: $100,000.00 valued on 2026-05-01 and 2026-06-15
	savedInv, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID:          "acct-brokerage",
			Name:        "Joint Taxable Brokerage",
			Owners:      []string{"Alice", "Bob"},
			Institution: "Vanguard",
			Kind:        "brokerage",
			AsOf:        "2026-05-01",
			Balance:     planning.KnownBalance(planning.USDFromCents(10_000_000)),
		},
	})
	if err != nil {
		t.Fatalf("SaveInvestmentAccount(May): %v", err)
	}
	if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID:          "acct-brokerage",
			Name:        "Joint Taxable Brokerage",
			Owners:      []string{"Alice", "Bob"},
			Institution: "Vanguard",
			Kind:        "brokerage",
			AsOf:        "2026-06-15",
			Balance:     planning.KnownBalance(planning.USDFromCents(10_000_000)),
		},
		Revision: savedInv.Revision,
	}); err != nil {
		t.Fatalf("SaveInvestmentAccount(June): %v", err)
	}

	// Mortgage: $200,000.00 secured by primary residence "home"
	apr := 0.06
	term := 360
	pi := planning.USDFromCents(119_910)
	if _, err := h.SaveLenderLoan(ctx, planning.LenderLoan{
		ID:                 "home-mortgage",
		Date:               "2020-05-01",
		Principal:          planning.USDFromCents(20_000_000),
		DefaultAPR:         &apr,
		OriginalTermMonths: &term,
		MonthlyPI:          &pi,
	}); err != nil {
		t.Fatalf("SaveLenderLoan: %v", err)
	}

	// Primary residence: purchasePrice $400,000.00, intentionally unvalued
	if _, err := h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{
		Property: planning.RealEstateProperty{
			ID:                        "home",
			Name:                      "Primary Residence",
			Kind:                      "primary_residence",
			Owner:                     "Alice",
			PurchaseDate:              "2020-05-01",
			PrimaryResidenceStartDate: "2020-05-01",
			PrimaryResidenceEndDate:   "2030-05-01",
			PurchasePrice:             planning.USDFromCents(40_000_000),
			LenderLoanID:              "home-mortgage",
		},
	}); err != nil {
		t.Fatalf("SaveRealEstateProperty: %v", err)
	}

	// Vehicle OtherAsset explicitly valued at $0.00
	usdZero := planning.USDFromCents(0)
	if _, err := h.SaveOtherAsset(ctx, planning.SaveOtherAssetRequest{
		Payload: planning.OtherAsset{
			ID:           "car",
			Kind:         planning.OtherAssetVehicle,
			Name:         "Family Sedan",
			ValuationUSD: &usdZero,
			ValuedAsOf:   "2026-05-01",
		},
		EffectiveAt: "2025-01-01",
	}); err != nil {
		t.Fatalf("SaveOtherAsset: %v", err)
	}
}

func buildCustomBundleFile(
	t *testing.T,
	destPath string,
	passphrase []byte,
	asOf string,
	sqliteIncluded bool,
	sqliteBytes []byte,
	snapBytes []byte,
	contHTML []byte,
	spouseHTML []byte,
	extraPackets []struct {
		path       string
		packetKind string
		viewScope  string
		body       []byte
	},
) {
	t.Helper()
	engVer := strings.TrimSpace(engine.Version())
	if engVer == "" {
		engVer = "test-engine"
	}

	type memberSpec struct {
		art  storage.BundleArtifact
		body []byte
	}
	members := []memberSpec{
		{
			art: storage.BundleArtifact{
				Kind:       storage.BundleArtifactKindPacket,
				Path:       storage.BundleContinuityPacketPath,
				ByteLength: int64(len(contHTML)),
				SHA256:     sha256Hex(contHTML),
				PacketKind: string(planning.PacketKindContinuity),
				ViewScope:  string(planning.ViewScopeExecutor),
			},
			body: contHTML,
		},
		{
			art: storage.BundleArtifact{
				Kind:       storage.BundleArtifactKindSnapshot,
				Path:       storage.BundleSnapshotPath,
				ByteLength: int64(len(snapBytes)),
				SHA256:     sha256Hex(snapBytes),
			},
			body: snapBytes,
		},
		{
			art: storage.BundleArtifact{
				Kind:       storage.BundleArtifactKindPacket,
				Path:       storage.BundleSpousePacketPath,
				ByteLength: int64(len(spouseHTML)),
				SHA256:     sha256Hex(spouseHTML),
				PacketKind: string(planning.PacketKindSpouse),
				ViewScope:  string(planning.ViewScopeSpouse),
			},
			body: spouseHTML,
		},
	}
	if sqliteIncluded {
		members = append(members, memberSpec{
			art: storage.BundleArtifact{
				Kind:       storage.BundleArtifactKindSQLite,
				Path:       storage.BundleSQLitePath,
				ByteLength: int64(len(sqliteBytes)),
				SHA256:     sha256Hex(sqliteBytes),
			},
			body: sqliteBytes,
		})
	}
	for _, ep := range extraPackets {
		members = append(members, memberSpec{
			art: storage.BundleArtifact{
				Kind:       storage.BundleArtifactKindPacket,
				Path:       ep.path,
				ByteLength: int64(len(ep.body)),
				SHA256:     sha256Hex(ep.body),
				PacketKind: ep.packetKind,
				ViewScope:  ep.viewScope,
			},
			body: ep.body,
		})
	}

	slices.SortFunc(members, func(a, b memberSpec) int {
		return strings.Compare(a.art.Path, b.art.Path)
	})
	artifacts := make([]storage.BundleArtifact, len(members))
	entries := make([]storage.BundleArchiveEntry, len(members))
	for i, m := range members {
		artifacts[i] = m.art
		entries[i] = storage.BundleArchiveEntry{
			Path: m.art.Path,
			Size: m.art.ByteLength,
			Body: bytes.NewReader(m.body),
		}
	}

	manifest := storage.BundleManifest{
		Format:         FormatV1,
		AsOf:           asOf,
		EngineVersion:  engVer,
		SQLiteIncluded: sqliteIncluded,
		Artifacts:      artifacts,
		Documents:      []storage.BundleDocument{},
	}
	opts := bundleManifestOpts()
	manifestRaw, err := storage.EncodeBundleManifest(manifest, opts)
	if err != nil {
		t.Fatalf("EncodeBundleManifest: %v", err)
	}

	f, err := os.OpenFile(destPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatalf("create custom bundle: %v", err)
	}
	defer f.Close()
	if err := storage.EncryptBundleStream(t.Context(), f, passphrase, manifestRaw, opts, entries); err != nil {
		t.Fatalf("EncryptBundleStream: %v", err)
	}
}

func assertNoScratchEntries(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir(%s): %v", dir, err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".planfi-") {
			t.Fatalf("leaked staging scratch entry %q in %s", e.Name(), dir)
		}
	}
}

func assertPrivatePermsUnix(t *testing.T, root string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		return
	}
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		info, err := os.Lstat(p)
		if err != nil {
			return err
		}
		perm := info.Mode().Perm()
		if info.IsDir() {
			if perm != 0o700 {
				t.Fatalf("directory %s mode = %04o, want 0700", p, perm)
			}
		} else {
			if perm != 0o600 {
				t.Fatalf("file %s mode = %04o, want 0600", p, perm)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("WalkDir(%s): %v", root, err)
	}
}

func TestContinuityBundleMatrix(t *testing.T) {
	ctx := t.Context()
	pass := []byte("matrix-passphrase-sentinel-2026")
	passOrig := append([]byte(nil), pass...)

	// Point PLANFI_DB at a poison path that must never be created or opened.
	poisonDB := filepath.Join(t.TempDir(), "must-not-open-default.sqlite")
	t.Setenv("PLANFI_DB", poisonDB)
	assertPoisonUntouched := func(t *testing.T) {
		t.Helper()
		if _, err := os.Lstat(poisonDB); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("PLANFI_DB poison path was touched: err=%v", err)
		}
	}

	t.Run("StandardProducer_SQLiteSource", func(t *testing.T) {
		if !sqliteEnabled {
			t.Skip("SQLite producer requires default build")
		}
		dir := t.TempDir()
		srcDB := filepath.Join(dir, "source.sqlite")
		seedContinuitySource(t, srcDB, 1_250_000, true)

		bundlePath := filepath.Join(dir, "family.bundle")
		expReceipt, err := Export(ctx, ExportRequest{
			Source:      srcDB,
			Destination: bundlePath,
			AsOf:        "2026-06-15",
		}, pass)
		if err != nil {
			t.Fatalf("Export: %v", err)
		}
		if expReceipt.SQLiteCheck != SQLiteCheckVerified || expReceipt.PortableRestore != PortableRestoreVerified || !expReceipt.Encrypted {
			t.Fatalf("unexpected export receipt: %+v", expReceipt)
		}

		verReceipt, err := Verify(ctx, bundlePath, pass)
		if err != nil {
			t.Fatalf("Verify: %v", err)
		}
		if verReceipt != expReceipt {
			t.Fatalf("Verify receipt = %+v, want %+v", verReceipt, expReceipt)
		}
		if !bytes.Equal(pass, passOrig) {
			t.Fatal("Verify mutated caller passphrase slice")
		}
		assertPoisonUntouched(t)

		outDir := filepath.Join(dir, "extracted")
		extReceipt, err := Extract(ctx, bundlePath, outDir, pass)
		if err != nil {
			t.Fatalf("Extract: %v", err)
		}
		if extReceipt != expReceipt {
			t.Fatalf("Extract receipt = %+v, want %+v", extReceipt, expReceipt)
		}
		if !bytes.Equal(pass, passOrig) {
			t.Fatal("Extract mutated caller passphrase slice")
		}
		assertPoisonUntouched(t)
		assertNoScratchEntries(t, dir)
		assertPrivatePermsUnix(t, outDir)

		// Verify extracted directory contains exact bundle members and no scratch files.
		entries, err := os.ReadDir(outDir)
		if err != nil {
			t.Fatalf("ReadDir(outDir): %v", err)
		}
		gotNames := make([]string, len(entries))
		for i, e := range entries {
			gotNames[i] = e.Name()
		}
		wantNames := []string{
			storage.BundleManifestPath,
			storage.BundleContinuityPacketPath,
			storage.BundleSnapshotPath,
			storage.BundleSQLitePath,
			storage.BundleSpousePacketPath,
		}
		slices.Sort(wantNames)
		if !slices.Equal(gotNames, wantNames) {
			t.Fatalf("extracted entries = %v, want %v", gotNames, wantNames)
		}

		// Both recovered SQLite and portable snapshot must verify independently.
		if _, err := storage.Verify(ctx, filepath.Join(outDir, storage.BundleSQLitePath)); err != nil {
			t.Fatalf("storage.Verify(extracted sqlite): %v", err)
		}
		restoredFromJSON := filepath.Join(dir, "restored-from-json.sqlite")
		if _, err := storage.ImportSnapshotFile(ctx, restoredFromJSON, filepath.Join(outDir, storage.BundleSnapshotPath)); err != nil {
			t.Fatalf("ImportSnapshotFile: %v", err)
		}
		if _, err := storage.Verify(ctx, restoredFromJSON); err != nil {
			t.Fatalf("storage.Verify(restored from snapshot): %v", err)
		}
	})

	t.Run("StandardProducer_NonSQLiteSources", func(t *testing.T) {
		if !sqliteEnabled {
			t.Skip("standard producer requires SQLite build")
		}
		cases := []struct {
			name string
			seed func(t *testing.T, target string)
		}{
			{
				name: "populated_memory",
				seed: func(t *testing.T, target string) {
					seedContinuitySource(t, target, 1_250_000, true)
				},
			},
			{
				name: "empty_memory_auto_seeded_start",
				seed: func(t *testing.T, _ string) {},
			},
			{
				name: "invest_only_memory_without_start",
				seed: func(t *testing.T, target string) {
					h, err := planning.Open(ctx, target)
					if err != nil {
						t.Fatalf("planning.Open: %v", err)
					}
					defer h.Close()
					if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
						Account: planning.InvestmentAccount{
							ID:          "acct-ira",
							Name:        "Traditional IRA",
							Owners:      []string{"Alice"},
							Institution: "Fidelity",
							Kind:        "traditional-ira",
							AsOf:        "2026-06-15",
							Balance:     planning.KnownBalance(planning.USDFromCents(5_000_000)),
						},
					}); err != nil {
						t.Fatalf("SaveInvestmentAccount: %v", err)
					}
				},
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				memTarget, _ := registerTestMemoryStore(t)
				tc.seed(t, memTarget)

				dir := t.TempDir()
				bundlePath := filepath.Join(dir, "mem.bundle")
				expReceipt, err := Export(ctx, ExportRequest{
					Source:      memTarget,
					Destination: bundlePath,
					AsOf:        "2026-06-15",
				}, pass)
				if err != nil {
					t.Fatalf("Export(%s): %v", tc.name, err)
				}
				if expReceipt.SQLiteCheck != SQLiteCheckVerified {
					t.Fatalf("Export SQLiteCheck = %q, want %q", expReceipt.SQLiteCheck, SQLiteCheckVerified)
				}
				verReceipt, err := Verify(ctx, bundlePath, pass)
				if err != nil {
					t.Fatalf("Verify(%s): %v", tc.name, err)
				}
				if verReceipt.SQLiteCheck != SQLiteCheckVerified || verReceipt.PortableRestore != PortableRestoreVerified {
					t.Fatalf("Verify receipt = %+v", verReceipt)
				}
				outDir := filepath.Join(dir, "extracted")
				extReceipt, err := Extract(ctx, bundlePath, outDir, pass)
				if err != nil {
					t.Fatalf("Extract(%s): %v", tc.name, err)
				}
				if extReceipt.SQLiteCheck != SQLiteCheckVerified {
					t.Fatalf("Extract receipt = %+v", extReceipt)
				}
				assertNoScratchEntries(t, dir)
				assertPrivatePermsUnix(t, outDir)
				assertPoisonUntouched(t)
			})
		}
	})

	t.Run("PortableOnlyProducer_To_CurrentReader", func(t *testing.T) {
		memTarget, _ := registerTestMemoryStore(t)
		seedContinuitySource(t, memTarget, 1_250_000, true)

		dir := t.TempDir()
		portableBundle := filepath.Join(dir, "portable-only.bundle")

		if !sqliteEnabled {
			// Directly produced by -tags planfi_nosqlite Export.
			expReceipt, err := Export(ctx, ExportRequest{
				Source:      memTarget,
				Destination: portableBundle,
				AsOf:        "2026-06-15",
			}, pass)
			if err != nil {
				t.Fatalf("Export(planfi_nosqlite): %v", err)
			}
			if expReceipt.SQLiteCheck != SQLiteCheckOmitted {
				t.Fatalf("Export SQLiteCheck = %q, want %q", expReceipt.SQLiteCheck, SQLiteCheckOmitted)
			}
		} else {
			// Synthesize an exact planfi_nosqlite producer bundle (sqliteIncluded=false)
			// from an exported bundle's snapshot and packets, then verify/extract on standard reader.
			stdBundle := filepath.Join(dir, "std.bundle")
			if _, err := Export(ctx, ExportRequest{
				Source:      memTarget,
				Destination: stdBundle,
				AsOf:        "2026-06-15",
			}, pass); err != nil {
				t.Fatalf("Export(std): %v", err)
			}
			u := unpackBundleForTest(t, stdBundle, pass)
			buildCustomBundleFile(
				t,
				portableBundle,
				pass,
				"2026-06-15",
				false,
				nil,
				u.members[storage.BundleSnapshotPath],
				u.members[storage.BundleContinuityPacketPath],
				u.members[storage.BundleSpousePacketPath],
				nil,
			)
		}

		verReceipt, err := Verify(ctx, portableBundle, pass)
		if err != nil {
			t.Fatalf("Verify(portable-only): %v", err)
		}
		if verReceipt.SQLiteCheck != SQLiteCheckOmitted || verReceipt.PortableRestore != PortableRestoreVerified || !verReceipt.Encrypted || verReceipt.AsOf != "2026-06-15" {
			t.Fatalf("Verify receipt = %+v, want sqliteCheck=omitted", verReceipt)
		}

		outDir := filepath.Join(dir, "extracted-portable")
		extReceipt, err := Extract(ctx, portableBundle, outDir, pass)
		if err != nil {
			t.Fatalf("Extract(portable-only): %v", err)
		}
		if extReceipt.SQLiteCheck != SQLiteCheckOmitted {
			t.Fatalf("Extract receipt = %+v, want sqliteCheck=omitted", extReceipt)
		}
		if _, err := os.Lstat(filepath.Join(outDir, storage.BundleSQLitePath)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("portable-only extraction unexpectedly created household.sqlite: err=%v", err)
		}
		assertNoScratchEntries(t, dir)
		assertPrivatePermsUnix(t, outDir)
		assertPoisonUntouched(t)

		if sqliteEnabled {
			// Standard reader can import a portable-only snapshot into fresh SQLite.
			importedDB := filepath.Join(dir, "from-portable.sqlite")
			if _, err := storage.ImportSnapshotFile(ctx, importedDB, filepath.Join(outDir, storage.BundleSnapshotPath)); err != nil {
				t.Fatalf("ImportSnapshotFile(portable-only -> sqlite): %v", err)
			}
			if _, err := storage.Verify(ctx, importedDB); err != nil {
				t.Fatalf("storage.Verify(from-portable.sqlite): %v", err)
			}
		}
	})

	t.Run("StandardBundleWithSQLite_To_NoSQLiteReader", func(t *testing.T) {
		if sqliteEnabled {
			t.Skip("sqliteCheck=unsupported is specific to -tags planfi_nosqlite readers")
		}
		memTarget, _ := registerTestMemoryStore(t)
		seedContinuitySource(t, memTarget, 1_250_000, true)

		dir := t.TempDir()
		portableBundle := filepath.Join(dir, "portable-base.bundle")
		if _, err := Export(ctx, ExportRequest{
			Source:      memTarget,
			Destination: portableBundle,
			AsOf:        "2026-06-15",
		}, pass); err != nil {
			t.Fatalf("Export(base): %v", err)
		}
		u := unpackBundleForTest(t, portableBundle, pass)

		// Assemble a valid FamilyContinuityBundle/v1 bundle with sqliteIncluded=true.
		fakeSQLite := append([]byte("SQLite format 3\x00"), bytes.Repeat([]byte{0x00}, 4080)...)
		stdShapedBundle := filepath.Join(dir, "std-with-sqlite.bundle")
		buildCustomBundleFile(
			t,
			stdShapedBundle,
			pass,
			"2026-06-15",
			true,
			fakeSQLite,
			u.members[storage.BundleSnapshotPath],
			u.members[storage.BundleContinuityPacketPath],
			u.members[storage.BundleSpousePacketPath],
			nil,
		)

		verReceipt, err := Verify(ctx, stdShapedBundle, pass)
		if err != nil {
			t.Fatalf("Verify(std bundle on planfi_nosqlite): %v", err)
		}
		if verReceipt.SQLiteCheck != SQLiteCheckUnsupported || verReceipt.PortableRestore != PortableRestoreVerified {
			t.Fatalf("Verify receipt = %+v, want sqliteCheck=unsupported, portableRestore=verified", verReceipt)
		}

		outDir := filepath.Join(dir, "extracted-nosqlite")
		extReceipt, err := Extract(ctx, stdShapedBundle, outDir, pass)
		if err != nil {
			t.Fatalf("Extract(std bundle on planfi_nosqlite): %v", err)
		}
		if extReceipt.SQLiteCheck != SQLiteCheckUnsupported || extReceipt.PortableRestore != PortableRestoreVerified {
			t.Fatalf("Extract receipt = %+v, want sqliteCheck=unsupported", extReceipt)
		}
		gotSQLite, err := os.ReadFile(filepath.Join(outDir, storage.BundleSQLitePath))
		if err != nil {
			t.Fatalf("read extracted household.sqlite: %v", err)
		}
		if !bytes.Equal(gotSQLite, fakeSQLite) {
			t.Fatal("extracted household.sqlite bytes differ from verified archive member")
		}
		assertNoScratchEntries(t, dir)
		assertPrivatePermsUnix(t, outDir)
		assertPoisonUntouched(t)
	})

	t.Run("LegacySQLiteV0_UpgradedParity_LeavesExtractedDBUntouched", func(t *testing.T) {
		if !sqliteEnabled {
			t.Skip("legacy SQLite v0 parity requires SQLite build")
		}
		legacyDB := createLegacyBudgetSQLiteV0(t, 1_250_000, "2026-05-01")
		dir := t.TempDir()
		bundlePath := filepath.Join(dir, "legacy-v0.bundle")

		expReceipt, err := Export(ctx, ExportRequest{
			Source:      legacyDB,
			Destination: bundlePath,
			AsOf:        "2026-06-15",
		}, pass)
		if err != nil {
			t.Fatalf("Export(legacy v0): %v", err)
		}
		if expReceipt.SQLiteCheck != SQLiteCheckVerified {
			t.Fatalf("Export receipt = %+v", expReceipt)
		}

		verReceipt, err := Verify(ctx, bundlePath, pass)
		if err != nil {
			t.Fatalf("Verify(legacy v0): %v", err)
		}
		if verReceipt.SQLiteCheck != SQLiteCheckVerified {
			t.Fatalf("Verify receipt = %+v", verReceipt)
		}

		outDir := filepath.Join(dir, "extracted-v0")
		extReceipt, err := Extract(ctx, bundlePath, outDir, pass)
		if err != nil {
			t.Fatalf("Extract(legacy v0): %v", err)
		}
		if extReceipt.SQLiteCheck != SQLiteCheckVerified {
			t.Fatalf("Extract receipt = %+v", extReceipt)
		}

		// Extracted household.sqlite must remain at v0 and match manifest SHA-256.
		extractedSQLite := filepath.Join(outDir, storage.BundleSQLitePath)
		if ver := readSQLiteUserVersion(t, extractedSQLite); ver != 0 {
			t.Fatalf("extracted legacy household.sqlite user_version = %d, want 0 (unmodified)", ver)
		}
		rawManifest, err := os.ReadFile(filepath.Join(outDir, storage.BundleManifestPath))
		if err != nil {
			t.Fatalf("read extracted manifest: %v", err)
		}
		var m storage.BundleManifest
		if err := json.Unmarshal(rawManifest, &m); err != nil {
			t.Fatalf("unmarshal manifest: %v", err)
		}
		gotSQLiteBytes, err := os.ReadFile(extractedSQLite)
		if err != nil {
			t.Fatalf("read extracted sqlite: %v", err)
		}
		for _, a := range m.Artifacts {
			if a.Path == storage.BundleSQLitePath && a.SHA256 != sha256Hex(gotSQLiteBytes) {
				t.Fatalf("extracted legacy sqlite sha256 mismatch vs manifest")
			}
		}
		assertNoScratchEntries(t, dir)
	})

	t.Run("MismatchedSQLiteVsSnapshot_RejectedFailClosed", func(t *testing.T) {
		if !sqliteEnabled {
			t.Skip("SQLite-vs-snapshot parity rejection requires SQLite build")
		}
		dir := t.TempDir()
		dbA := filepath.Join(dir, "state-a.sqlite")
		dbB := filepath.Join(dir, "state-b.sqlite")
		seedContinuitySource(t, dbA, 1_250_000, false)
		seedContinuitySource(t, dbB, 1_250_001, false) // differs by $0.01

		bundleA := filepath.Join(dir, "a.bundle")
		bundleB := filepath.Join(dir, "b.bundle")
		if _, err := Export(ctx, ExportRequest{Source: dbA, Destination: bundleA, AsOf: "2026-06-15"}, pass); err != nil {
			t.Fatalf("Export(A): %v", err)
		}
		if _, err := Export(ctx, ExportRequest{Source: dbB, Destination: bundleB, AsOf: "2026-06-15"}, pass); err != nil {
			t.Fatalf("Export(B): %v", err)
		}
		uA := unpackBundleForTest(t, bundleA, pass)
		uB := unpackBundleForTest(t, bundleB, pass)

		// Authenticated bundle mixing State A's portable snapshot with State B's valid SQLite DB.
		mismatchedPath := filepath.Join(dir, "mismatched.bundle")
		buildCustomBundleFile(
			t,
			mismatchedPath,
			pass,
			"2026-06-15",
			true,
			uB.members[storage.BundleSQLitePath],
			uA.members[storage.BundleSnapshotPath],
			uA.members[storage.BundleContinuityPacketPath],
			uA.members[storage.BundleSpousePacketPath],
			nil,
		)

		_, err := Verify(ctx, mismatchedPath, pass)
		if CodeOf(err) != ErrorCodeInvalidBundle {
			t.Fatalf("Verify(mismatched) error = %v (code=%q), want %q", err, CodeOf(err), ErrorCodeInvalidBundle)
		}
		assertSanitizedError(t, err, mismatchedPath, string(pass), "12500")

		outDir := filepath.Join(dir, "must-not-publish")
		_, err = Extract(ctx, mismatchedPath, outDir, pass)
		if CodeOf(err) != ErrorCodeInvalidBundle {
			t.Fatalf("Extract(mismatched) error = %v (code=%q), want %q", err, CodeOf(err), ErrorCodeInvalidBundle)
		}
		if _, statErr := os.Lstat(outDir); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("Extract published destination on mismatched bundle: statErr=%v", statErr)
		}
		assertNoScratchEntries(t, dir)

		// Also test same final balance ($12,500.00) with divergent revision/audit history.
		dbC := filepath.Join(dir, "state-c.sqlite")
		cashRevC := seedContinuitySource(t, dbC, 1_250_000, false)
		hC, err := planning.Open(ctx, dbC)
		if err != nil {
			t.Fatalf("planning.Open(C): %v", err)
		}
		// Write $12,500.01 then back to $12,500.00: same current balance, extra audit/revision history.
		cashRevC, err = hC.SetOpeningCash(ctx, "2026-05-01", planning.USDFromCents(1_250_001), cashRevC)
		if err != nil {
			hC.Close()
			t.Fatalf("SetOpeningCash(+1c): %v", err)
		}
		if _, err := hC.SetOpeningCash(ctx, "2026-05-01", planning.USDFromCents(1_250_000), cashRevC); err != nil {
			hC.Close()
			t.Fatalf("SetOpeningCash(restore): %v", err)
		}
		hC.Close()

		bundleC := filepath.Join(dir, "c.bundle")
		if _, err := Export(ctx, ExportRequest{Source: dbC, Destination: bundleC, AsOf: "2026-06-15"}, pass); err != nil {
			t.Fatalf("Export(C): %v", err)
		}
		uC := unpackBundleForTest(t, bundleC, pass)

		mismatchedRevPath := filepath.Join(dir, "mismatched-rev.bundle")
		buildCustomBundleFile(
			t,
			mismatchedRevPath,
			pass,
			"2026-06-15",
			true,
			uC.members[storage.BundleSQLitePath],
			uA.members[storage.BundleSnapshotPath],
			uA.members[storage.BundleContinuityPacketPath],
			uA.members[storage.BundleSpousePacketPath],
			nil,
		)
		_, err = Verify(ctx, mismatchedRevPath, pass)
		if CodeOf(err) != ErrorCodeInvalidBundle {
			t.Fatalf("Verify(mismatched revision/history) error = %v (code=%q), want %q", err, CodeOf(err), ErrorCodeInvalidBundle)
		}
	})

	t.Run("ExtraRecognizedPacketIdentity_Accepted", func(t *testing.T) {
		memTarget, _ := registerTestMemoryStore(t)
		seedContinuitySource(t, memTarget, 1_250_000, false)

		dir := t.TempDir()
		baseBundle := filepath.Join(dir, "base.bundle")
		if _, err := Export(ctx, ExportRequest{Source: memTarget, Destination: baseBundle, AsOf: "2026-06-15"}, pass); err != nil {
			t.Fatalf("Export(base): %v", err)
		}
		u := unpackBundleForTest(t, baseBundle, pass)

		cpaHTML := []byte("<!doctype html><html><body>CPA Packet 2026-06-15</body></html>\n")
		extraBundle := filepath.Join(dir, "extra-packet.bundle")
		buildCustomBundleFile(
			t,
			extraBundle,
			pass,
			"2026-06-15",
			u.manifest.SQLiteIncluded,
			u.members[storage.BundleSQLitePath],
			u.members[storage.BundleSnapshotPath],
			u.members[storage.BundleContinuityPacketPath],
			u.members[storage.BundleSpousePacketPath],
			[]struct {
				path       string
				packetKind string
				viewScope  string
				body       []byte
			}{
				{
					path:       "cpa.html",
					packetKind: string(planning.PacketKindCPA),
					viewScope:  string(planning.ViewScopeCPA),
					body:       cpaHTML,
				},
			},
		)

		verReceipt, err := Verify(ctx, extraBundle, pass)
		if err != nil {
			t.Fatalf("Verify(extra recognized packet): %v", err)
		}
		wantCheck := SQLiteCheckOmitted
		if sqliteEnabled {
			wantCheck = SQLiteCheckVerified
		}
		if verReceipt.SQLiteCheck != wantCheck {
			t.Fatalf("Verify SQLiteCheck = %q, want %q", verReceipt.SQLiteCheck, wantCheck)
		}

		outDir := filepath.Join(dir, "extracted-extra")
		if _, err := Extract(ctx, extraBundle, outDir, pass); err != nil {
			t.Fatalf("Extract(extra recognized packet): %v", err)
		}
		gotCPA, err := os.ReadFile(filepath.Join(outDir, "cpa.html"))
		if err != nil {
			t.Fatalf("read extracted cpa.html: %v", err)
		}
		if !bytes.Equal(gotCPA, cpaHTML) {
			t.Fatalf("extracted cpa.html mismatch")
		}
		assertNoScratchEntries(t, dir)
		assertPrivatePermsUnix(t, outDir)
	})

	t.Run("Extract_NoReplace_Errors_And_ZeroURIOpensWithEmbeddedPDF", func(t *testing.T) {
		memTarget, _ := registerTestMemoryStore(t)
		docRoot := t.TempDir()
		pdfBytes := []byte("%PDF-1.4\n% synthetic test pdf\n%%EOF\n")
		pdfSum := sha256.Sum256(pdfBytes)
		pdfSHA := hex.EncodeToString(pdfSum[:])
		pdfFile := filepath.Join(docRoot, "trust.pdf")
		if err := os.WriteFile(pdfFile, pdfBytes, 0o600); err != nil {
			t.Fatalf("WriteFile(pdf): %v", err)
		}
		pdfURI := fileURIForLocalPath(pdfFile)

		h, err := planning.Open(ctx, memTarget)
		if err != nil {
			t.Fatalf("planning.Open: %v", err)
		}
		if _, err := h.SetOpeningCash(ctx, "2026-05-01", planning.USDFromCents(1_250_000), ""); err != nil {
			h.Close()
			t.Fatalf("SetOpeningCash: %v", err)
		}
		if _, err := h.SaveDocumentRef(ctx, planning.SaveDocumentRefRequest{
			Payload: planning.DocumentRef{
				ID:            "doc-trust",
				Kind:          planning.DocumentKindTrust,
				Title:         "Revocable Trust",
				URI:           pdfURI,
				SHA256:        pdfSHA,
				EffectiveDate: "2026-01-01",
			},
			EffectiveAt: "2026-01-01",
		}); err != nil {
			h.Close()
			t.Fatalf("SaveDocumentRef: %v", err)
		}
		h.Close()

		dir := t.TempDir()
		bundlePath := filepath.Join(dir, "with-pdf.bundle")
		if _, err := Export(ctx, ExportRequest{
			Source:           memTarget,
			Destination:      bundlePath,
			AsOf:             "2026-06-15",
			DocumentRoot:     docRoot,
			EmbedDocumentIDs: []string{"doc-trust"},
		}, pass); err != nil {
			t.Fatalf("Export(with PDF): %v", err)
		}

		// Delete original PDF before Verify/Extract to prove zero document URI opens.
		if err := os.Remove(pdfFile); err != nil {
			t.Fatalf("remove original PDF: %v", err)
		}

		if _, err := Verify(ctx, bundlePath, pass); err != nil {
			t.Fatalf("Verify after deleting source PDF: %v", err)
		}

		// Existing file, empty directory, and symlink must all fail with already_exists.
		existingFile := filepath.Join(dir, "existing-file")
		if err := os.WriteFile(existingFile, []byte("keep-me"), 0o600); err != nil {
			t.Fatalf("write existingFile: %v", err)
		}
		if _, err := Extract(ctx, bundlePath, existingFile, pass); CodeOf(err) != ErrorCodeAlreadyExists {
			t.Fatalf("Extract(existing file) = %v, want already_exists", err)
		}
		if got, _ := os.ReadFile(existingFile); string(got) != "keep-me" {
			t.Fatalf("existingFile was modified: %q", string(got))
		}

		// Existing empty directory must fail with already_exists.
		existingDir := filepath.Join(dir, "existing-empty-dir")
		if err := os.Mkdir(existingDir, 0o700); err != nil {
			t.Fatalf("mkdir existingDir: %v", err)
		}
		if _, err := Extract(ctx, bundlePath, existingDir, pass); CodeOf(err) != ErrorCodeAlreadyExists {
			t.Fatalf("Extract(existing empty dir) = %v, want already_exists", err)
		}

		// Legacy encrypted SQLite backup must fail with incompatible_version and publish nothing.
		if sqliteEnabled {
			legacyDB := filepath.Join(dir, "legacy-backup-src.sqlite")
			seedContinuitySource(t, legacyDB, 500_000, false)
			legacyEncPath := filepath.Join(dir, "legacy-sqlite-backup.plfienc")
			if _, err := storage.BackupEncrypted(ctx, legacyDB, legacyEncPath, pass); err != nil {
				t.Fatalf("BackupEncrypted: %v", err)
			}
			if _, err := Verify(ctx, legacyEncPath, pass); CodeOf(err) != ErrorCodeIncompatibleVersion {
				t.Fatalf("Verify(legacy encrypted sqlite) = %v, want incompatible_version", err)
			}
			wrongKindDir := filepath.Join(dir, "wrong-kind-out")
			if _, err := Extract(ctx, legacyEncPath, wrongKindDir, pass); CodeOf(err) != ErrorCodeIncompatibleVersion {
				t.Fatalf("Extract(legacy encrypted sqlite) = %v, want incompatible_version", err)
			}
			if _, statErr := os.Lstat(wrongKindDir); !errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("wrongKindDir created on legacy sqlite backup: %v", statErr)
			}
		}

		// Wrong passphrase fails with authentication_failed and leaves no destination/scratch.
		badDir := filepath.Join(dir, "bad-pass-out")
		_, err = Extract(ctx, bundlePath, badDir, []byte("wrong-secret-sentinel"))
		if CodeOf(err) != ErrorCodeAuthenticationFailed {
			t.Fatalf("Extract(wrong pass) = %v, want authentication_failed", err)
		}
		assertSanitizedError(t, err, bundlePath, badDir, "wrong-secret-sentinel")
		if _, statErr := os.Lstat(badDir); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("badDir created on wrong passphrase: %v", statErr)
		}

		// Canceled context fails with canceled and leaves no destination/scratch.
		cancelCtx, cancel := context.WithCancel(ctx)
		cancel()
		cancelDir := filepath.Join(dir, "cancel-out")
		if _, err := Extract(cancelCtx, bundlePath, cancelDir, pass); CodeOf(err) != ErrorCodeCanceled {
			t.Fatalf("Extract(canceled) = %v, want canceled", err)
		}
		if _, statErr := os.Lstat(cancelDir); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("cancelDir created on canceled context: %v", statErr)
		}

		// Successful extraction restores documents/<sha256>.pdf with private perms.
		outDir := filepath.Join(dir, "extracted-pdf")
		if _, err := Extract(ctx, bundlePath, outDir, pass); err != nil {
			t.Fatalf("Extract(with PDF): %v", err)
		}
		gotPDF, err := os.ReadFile(filepath.Join(outDir, "documents", pdfSHA+".pdf"))
		if err != nil {
			t.Fatalf("read extracted PDF: %v", err)
		}
		if !bytes.Equal(gotPDF, pdfBytes) {
			t.Fatal("extracted PDF bytes mismatch")
		}
		assertNoScratchEntries(t, dir)
		assertPrivatePermsUnix(t, outDir)
	})
}

func TestContinuityBundleFinancialParity(t *testing.T) {
	ctx := t.Context()
	const asOf = "2026-06-15"
	pass := []byte("financial-parity-passphrase-2026")

	makeSource := func(t *testing.T, cashCents int64) string {
		t.Helper()
		if sqliteEnabled {
			dbPath := filepath.Join(t.TempDir(), "household.sqlite")
			seedWorkedCase2HouseholdAt(t, dbPath, cashCents)
			return dbPath
		}
		memTarget, _ := registerTestMemoryStore(t)
		seedWorkedCase2HouseholdAt(t, memTarget, cashCents)
		return memTarget
	}

	restoreSnapshotTarget := func(t *testing.T, snapPath string) string {
		t.Helper()
		if sqliteEnabled {
			dst := filepath.Join(t.TempDir(), "restored-portable.sqlite")
			if _, err := storage.ImportSnapshotFile(ctx, dst, snapPath); err != nil {
				t.Fatalf("ImportSnapshotFile: %v", err)
			}
			if _, err := storage.Verify(ctx, dst); err != nil {
				t.Fatalf("storage.Verify(restored-portable): %v", err)
			}
			return dst
		}
		dst, _ := registerTestMemoryStore(t)
		if _, err := storage.ImportSnapshotFile(ctx, dst, snapPath); err != nil {
			t.Fatalf("ImportSnapshotFile(memory): %v", err)
		}
		if _, err := storage.Verify(ctx, dst); err != nil {
			t.Fatalf("storage.Verify(restored-memory): %v", err)
		}
		return dst
	}

	exportPacketsAndRender := func(t *testing.T, target string, engineVersion string, marketVals map[string]planning.USD) (planning.SpousePacket, planning.ContinuityPacket, []byte, []byte) {
		t.Helper()
		var spousePkt planning.SpousePacket
		var contPkt planning.ContinuityPacket
		err := storage.InspectRecords(ctx, target, func(r storage.Reader, _ int) error {
			spRes, err := planning.ExportPacketFromReader(ctx, r, planning.ExportPacketRequest{
				Kind:                   planning.PacketKindSpouse,
				AsOf:                   asOf,
				Format:                 planning.PacketFormatHTML,
				RealEstateMarketValues: marketVals,
			})
			if err != nil {
				return err
			}
			spousePkt = *spRes.Spouse
			contRes, err := planning.ExportPacketFromReader(ctx, r, planning.ExportPacketRequest{
				Kind:                   planning.PacketKindContinuity,
				AsOf:                   asOf,
				Format:                 planning.PacketFormatHTML,
				RealEstateMarketValues: marketVals,
			})
			if err != nil {
				return err
			}
			contPkt = *contRes.Continuity
			return nil
		})
		if err != nil {
			t.Fatalf("InspectRecords(%s): %v", target, err)
		}
		var spBuf, contBuf bytes.Buffer
		if err := packethtml.RenderSpouse(&spBuf, spousePkt, engineVersion); err != nil {
			t.Fatalf("RenderSpouse: %v", err)
		}
		if err := packethtml.RenderContinuity(&contBuf, contPkt, engineVersion); err != nil {
			t.Fatalf("RenderContinuity: %v", err)
		}
		return spousePkt, contPkt, spBuf.Bytes(), contBuf.Bytes()
	}

	assertUnvaluedBaseline := func(t *testing.T, label string, pkt planning.SpousePacket, wantKnownCents int64) {
		t.Helper()
		if pkt.Completeness.Complete {
			t.Fatalf("%s: completeness.complete = true, want false", label)
		}
		if !slices.Contains(pkt.Completeness.MissingInputs, "property:home") {
			t.Fatalf("%s: missingInputs = %v, want property:home", label, pkt.Completeness.MissingInputs)
		}
		if _, known := pkt.BalanceSheet.NetWorth.Value(); known {
			t.Fatalf("%s: NetWorth must be Unavailable, got %v", label, pkt.BalanceSheet.NetWorth)
		}
		if _, known := pkt.BalanceSheet.RealEstate.Total.Value(); known {
			t.Fatalf("%s: RealEstate.Total must be Unavailable, got %v", label, pkt.BalanceSheet.RealEstate.Total)
		}
		knw, knwKnown := pkt.BalanceSheet.KnownNetWorth.Value()
		if !knwKnown || knw.Cents() != wantKnownCents {
			t.Fatalf("%s: KnownNetWorth = (%s, %t), want (%d cents, true)", label, knw, knwKnown, wantKnownCents)
		}
		otherTot, otherKnown := pkt.BalanceSheet.OtherAssets.Total.Value()
		if !otherKnown || otherTot.Cents() != 0 {
			t.Fatalf("%s: OtherAssets.Total = (%s, %t), want ($0.00, true)", label, otherTot, otherKnown)
		}
		var foundHome, foundCar bool
		for _, it := range pkt.BalanceSheet.Items {
			switch {
			case it.Source == "real-estate" && it.ID == "home":
				foundHome = true
				if _, known := it.Value.Value(); known {
					t.Fatalf("%s: home must be Unavailable (Known=false)", label)
				}
			case it.Source == "other-asset" && it.ID == "car":
				foundCar = true
				v, known := it.Value.Value()
				if !known || v.Cents() != 0 {
					t.Fatalf("%s: car must be Known $0.00, got (%v, %t)", label, v, known)
				}
			}
		}
		if !foundHome || !foundCar {
			t.Fatalf("%s: expected home (%t) and car (%t) in balance sheet items", label, foundHome, foundCar)
		}
		if !pkt.NetWorthBridge.Available || pkt.NetWorthBridge.Result == nil || !pkt.NetWorthBridge.Result.ReconciledToCent {
			t.Fatalf("%s: NetWorthBridge must be available and reconcile to the cent", label)
		}
	}

	assertValuedCase3 := func(t *testing.T, label string, pkt planning.SpousePacket) {
		t.Helper()
		const wantCents = int64(36_250_000) // $362,500.00
		if !pkt.Completeness.Complete || len(pkt.Completeness.MissingInputs) != 0 {
			t.Fatalf("%s: completeness = (%t, %v), want (true, empty)", label, pkt.Completeness.Complete, pkt.Completeness.MissingInputs)
		}
		nw, nwKnown := pkt.BalanceSheet.NetWorth.Value()
		if !nwKnown || nw.Cents() != wantCents {
			t.Fatalf("%s: NetWorth = (%s, %t), want ($362,500.00, true)", label, nw, nwKnown)
		}
		knw, knwKnown := pkt.BalanceSheet.KnownNetWorth.Value()
		if !knwKnown || knw.Cents() != wantCents {
			t.Fatalf("%s: KnownNetWorth = (%s, %t), want ($362,500.00, true)", label, knw, knwKnown)
		}
		otherTot, otherKnown := pkt.BalanceSheet.OtherAssets.Total.Value()
		if !otherKnown || otherTot.Cents() != 0 {
			t.Fatalf("%s: OtherAssets.Total = (%s, %t), want ($0.00, true)", label, otherTot, otherKnown)
		}
		if !pkt.NetWorthBridge.Available || pkt.NetWorthBridge.Result == nil || !pkt.NetWorthBridge.Result.ReconciledToCent {
			t.Fatalf("%s: NetWorthBridge must be available and reconcile to the cent", label)
		}
		br := pkt.NetWorthBridge.Result
		if _, openKnown := br.OpeningNetWorth.Value(); openKnown {
			t.Fatalf("%s: OpeningNetWorth must remain Unavailable without May 31 mark", label)
		}
		closeNW, closeKnown := br.ClosingNetWorth.Value()
		if !closeKnown || closeNW.Cents() != wantCents {
			t.Fatalf("%s: ClosingNetWorth = (%s, %t), want ($362,500.00, true)", label, closeNW, closeKnown)
		}
	}

	runRoundTrip := func(t *testing.T, source string) (outDir string, engVersion string, extractedSpouseHTML []byte, extractedContHTML []byte, restoredTargets []string) {
		t.Helper()
		dir := t.TempDir()
		bundlePath := filepath.Join(dir, "parity.bundle")
		if _, err := Export(ctx, ExportRequest{
			Source:      source,
			Destination: bundlePath,
			AsOf:        asOf,
		}, pass); err != nil {
			t.Fatalf("Export: %v", err)
		}
		if _, err := Verify(ctx, bundlePath, pass); err != nil {
			t.Fatalf("Verify: %v", err)
		}
		outDir = filepath.Join(dir, "extracted")
		if _, err := Extract(ctx, bundlePath, outDir, pass); err != nil {
			t.Fatalf("Extract: %v", err)
		}
		rawManifest, err := os.ReadFile(filepath.Join(outDir, storage.BundleManifestPath))
		if err != nil {
			t.Fatalf("read manifest: %v", err)
		}
		var m storage.BundleManifest
		if err := json.Unmarshal(rawManifest, &m); err != nil {
			t.Fatalf("unmarshal manifest: %v", err)
		}
		engVersion = m.EngineVersion
		extractedSpouseHTML, err = os.ReadFile(filepath.Join(outDir, storage.BundleSpousePacketPath))
		if err != nil {
			t.Fatalf("read extracted spouse.html: %v", err)
		}
		extractedContHTML, err = os.ReadFile(filepath.Join(outDir, storage.BundleContinuityPacketPath))
		if err != nil {
			t.Fatalf("read extracted continuity.html: %v", err)
		}
		restoredTargets = []string{restoreSnapshotTarget(t, filepath.Join(outDir, storage.BundleSnapshotPath))}
		if sqliteEnabled {
			restoredTargets = append(restoredTargets, filepath.Join(outDir, storage.BundleSQLitePath))
		}
		return outDir, engVersion, extractedSpouseHTML, extractedContHTML, restoredTargets
	}

	t.Run("Case1_UnvaluedHome_And_KnownZeroVehicle_Minus87500", func(t *testing.T) {
		src := makeSource(t, 1_250_000)
		_, engVer, extSpouseHTML, extContHTML, restoredTargets := runRoundTrip(t, src)

		preSpouse, _, preSpouseHTML, preContHTML := exportPacketsAndRender(t, src, engVer, nil)
		assertUnvaluedBaseline(t, "Case1/pre-export", preSpouse, -8_750_000)
		if !bytes.Equal(preSpouseHTML, extSpouseHTML) {
			t.Fatal("Case1: extracted spouse.html differs from pre-export standalone render")
		}
		if !bytes.Equal(preContHTML, extContHTML) {
			t.Fatal("Case1: extracted continuity.html differs from pre-export standalone render")
		}

		for i, target := range restoredTargets {
			gotSpouse, _, gotSpouseHTML, gotContHTML := exportPacketsAndRender(t, target, engVer, nil)
			assertUnvaluedBaseline(t, "Case1/restored", gotSpouse, -8_750_000)
			if !bytes.Equal(gotSpouseHTML, extSpouseHTML) {
				t.Fatalf("Case1/restored[%d]: re-rendered spouse.html is not byte-identical to extracted spouse.html", i)
			}
			if !bytes.Equal(gotContHTML, extContHTML) {
				t.Fatalf("Case1/restored[%d]: re-rendered continuity.html is not byte-identical to extracted continuity.html", i)
			}
		}
	})

	t.Run("Case2_PlusOneCentCash_Minus87499_99", func(t *testing.T) {
		src := makeSource(t, 1_250_001)
		_, engVer, extSpouseHTML, extContHTML, restoredTargets := runRoundTrip(t, src)

		preSpouse, _, preSpouseHTML, preContHTML := exportPacketsAndRender(t, src, engVer, nil)
		assertUnvaluedBaseline(t, "Case2/pre-export", preSpouse, -8_749_999)
		if !bytes.Equal(preSpouseHTML, extSpouseHTML) {
			t.Fatal("Case2: extracted spouse.html differs from pre-export standalone render")
		}
		if !bytes.Equal(preContHTML, extContHTML) {
			t.Fatal("Case2: extracted continuity.html differs from pre-export standalone render")
		}

		for i, target := range restoredTargets {
			gotSpouse, _, gotSpouseHTML, gotContHTML := exportPacketsAndRender(t, target, engVer, nil)
			assertUnvaluedBaseline(t, "Case2/restored", gotSpouse, -8_749_999)
			if !bytes.Equal(gotSpouseHTML, extSpouseHTML) {
				t.Fatalf("Case2/restored[%d]: re-rendered spouse.html is not byte-identical to extracted spouse.html", i)
			}
			if !bytes.Equal(gotContHTML, extContHTML) {
				t.Fatalf("Case2/restored[%d]: re-rendered continuity.html is not byte-identical to extracted continuity.html", i)
			}
		}
	})

	t.Run("Case3_NonMutatingCallerSupplied450kValuation_362500", func(t *testing.T) {
		src := makeSource(t, 1_250_000)
		marketVals := map[string]planning.USD{"home": planning.USDFromCents(45_000_000)}

		// Non-mutating caller-supplied valuation BEFORE export.
		engVer := strings.TrimSpace(engine.Version())
		preMarkedSpouse, _, preMarkedHTML, _ := exportPacketsAndRender(t, src, engVer, marketVals)
		assertValuedCase3(t, "Case3/pre-export-marked", preMarkedSpouse)

		// Export, verify, extract, and restore must NOT persist the caller-supplied mark.
		_, bundleEngVer, extSpouseHTML, extContHTML, restoredTargets := runRoundTrip(t, src)
		if bundleEngVer != engVer {
			preMarkedSpouse, _, preMarkedHTML, _ = exportPacketsAndRender(t, src, bundleEngVer, marketVals)
			assertValuedCase3(t, "Case3/pre-export-marked", preMarkedSpouse)
		}

		for i, target := range restoredTargets {
			// Default read after restore still leaves home unvalued and vehicle at known $0.00.
			defSpouse, _, defSpouseHTML, defContHTML := exportPacketsAndRender(t, target, bundleEngVer, nil)
			assertUnvaluedBaseline(t, "Case3/restored-default", defSpouse, -8_750_000)
			if !bytes.Equal(defSpouseHTML, extSpouseHTML) {
				t.Fatalf("Case3/restored[%d]: default re-rendered spouse.html differs from extracted spouse.html", i)
			}
			if !bytes.Equal(defContHTML, extContHTML) {
				t.Fatalf("Case3/restored[%d]: default re-rendered continuity.html differs from extracted continuity.html", i)
			}

			// Re-applying the same caller-supplied valuation on restored store gives exact $362,500.00 and byte-identical HTML.
			markedSpouse, _, markedHTML, _ := exportPacketsAndRender(t, target, bundleEngVer, marketVals)
			assertValuedCase3(t, "Case3/restored-marked", markedSpouse)
			if !bytes.Equal(markedHTML, preMarkedHTML) {
				t.Fatalf("Case3/restored[%d]: marked spouse.html differs from pre-export marked render", i)
			}
		}
	})
}

func assertSanitizedError(t *testing.T, err error, forbidden ...string) {
	t.Helper()
	if err == nil {
		t.Fatal("expected non-nil error")
	}
	msg := err.Error()
	for _, secret := range forbidden {
		if secret != "" && strings.Contains(msg, secret) {
			t.Fatalf("error message leaked sensitive token %q: %s", secret, msg)
		}
	}
}
