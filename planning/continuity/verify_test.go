package continuity

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	engine "github.com/KameronKales/planfi-cli"
	"github.com/KameronKales/planfi-cli/household"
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

	t.Run("LegacySQLiteV7_Populated_BothRecoveryPathsMatch", func(t *testing.T) {
		if !sqliteEnabled {
			t.Skip("legacy SQLite v7 parity requires SQLite build")
		}
		v7DB := createLegacySQLiteV7(t, 1_250_000, 10_000_000)
		dir := t.TempDir()
		bundlePath := filepath.Join(dir, "legacy-v7.bundle")

		expReceipt, err := Export(ctx, ExportRequest{
			Source:      v7DB,
			Destination: bundlePath,
			AsOf:        "2026-06-15",
		}, pass)
		if err != nil {
			t.Fatalf("Export(legacy v7): %v", err)
		}
		if expReceipt.SQLiteCheck != SQLiteCheckVerified || expReceipt.PortableRestore != PortableRestoreVerified {
			t.Fatalf("Export(legacy v7) receipt = %+v", expReceipt)
		}
		if ver := readSQLiteUserVersion(t, v7DB); ver != 7 {
			t.Fatalf("source v7 sqlite user_version mutated to %d, want 7", ver)
		}

		verReceipt, err := Verify(ctx, bundlePath, pass)
		if err != nil {
			t.Fatalf("Verify(legacy v7): %v", err)
		}
		if verReceipt.SQLiteCheck != SQLiteCheckVerified || verReceipt.PortableRestore != PortableRestoreVerified {
			t.Fatalf("Verify(legacy v7) receipt = %+v", verReceipt)
		}

		outDir := filepath.Join(dir, "extracted-v7")
		extReceipt, err := Extract(ctx, bundlePath, outDir, pass)
		if err != nil {
			t.Fatalf("Extract(legacy v7): %v", err)
		}
		if extReceipt.SQLiteCheck != SQLiteCheckVerified || extReceipt.PortableRestore != PortableRestoreVerified {
			t.Fatalf("Extract(legacy v7) receipt = %+v", extReceipt)
		}

		// Extracted household.sqlite must remain untouched at v7.
		extractedSQLite := filepath.Join(outDir, storage.BundleSQLitePath)
		if ver := readSQLiteUserVersion(t, extractedSQLite); ver != 7 {
			t.Fatalf("extracted v7 household.sqlite user_version = %d, want 7", ver)
		}

		// Actual Recovery Path A: open a copy of extracted household.sqlite (migrating v7 -> Version).
		recoveredSQLite := filepath.Join(dir, "recovered-sqlite.sqlite")
		rawExtractedSQLite, err := os.ReadFile(extractedSQLite)
		if err != nil {
			t.Fatalf("read extracted v7 sqlite: %v", err)
		}
		if err := os.WriteFile(recoveredSQLite, rawExtractedSQLite, 0o600); err != nil {
			t.Fatalf("write recoveredSQLite copy: %v", err)
		}
		migDB, err := storage.Open(ctx, recoveredSQLite)
		if err != nil {
			t.Fatalf("storage.Open(migrated v7 sqlite): %v", err)
		}
		if err := migDB.Close(); err != nil {
			t.Fatalf("close migrated v7 sqlite: %v", err)
		}
		verSQLite, err := storage.Verify(ctx, recoveredSQLite)
		if err != nil {
			t.Fatalf("storage.Verify(migrated v7 sqlite): %v", err)
		}

		// Actual Recovery Path B: import extracted household-snapshot.json into a fresh SQLite store.
		recoveredPortableSQLite := filepath.Join(dir, "recovered-portable.sqlite")
		if _, err := storage.ImportSnapshotFile(ctx, recoveredPortableSQLite, filepath.Join(outDir, storage.BundleSnapshotPath)); err != nil {
			t.Fatalf("ImportSnapshotFile(v7 -> sqlite): %v", err)
		}
		verPortableSQLite, err := storage.Verify(ctx, recoveredPortableSQLite)
		if err != nil {
			t.Fatalf("storage.Verify(v7 portable -> sqlite): %v", err)
		}

		// Actual Recovery Path C: import extracted household-snapshot.json into a fresh Memory store.
		recoveredPortableMem, _ := registerTestMemoryStore(t)
		if _, err := storage.ImportSnapshotFile(ctx, recoveredPortableMem, filepath.Join(outDir, storage.BundleSnapshotPath)); err != nil {
			t.Fatalf("ImportSnapshotFile(v7 -> memory): %v", err)
		}
		verPortableMem, err := storage.Verify(ctx, recoveredPortableMem)
		if err != nil {
			t.Fatalf("storage.Verify(v7 portable -> memory): %v", err)
		}

		// All three actual recovery paths must preserve backfilled investment_valuation and quote_observation rows.
		for label, ver := range map[string]storage.Verification{
			"sqlite-migrated": verSQLite,
			"portable-sqlite": verPortableSQLite,
			"portable-memory": verPortableMem,
		} {
			if ver.Records["investment_valuation"] != 1 {
				t.Fatalf("%s: investment_valuation = %d, want 1", label, ver.Records["investment_valuation"])
			}
			if ver.Records["quote_observation"] != 1 {
				t.Fatalf("%s: quote_observation = %d, want 1", label, ver.Records["quote_observation"])
			}
		}

		// Full canonical snapshots of both actual recovery paths must agree identically.
		exportSnap := func(target string) storage.Snapshot {
			var buf bytes.Buffer
			if _, err := storage.ExportSnapshot(ctx, target, &buf); err != nil {
				t.Fatalf("ExportSnapshot(%s): %v", target, err)
			}
			snap, err := decodeCanonicalSnapshot(buf.Bytes())
			if err != nil {
				t.Fatalf("decodeCanonicalSnapshot(%s): %v", target, err)
			}
			return snap
		}
		snapSQLite := exportSnap(recoveredSQLite)
		snapPortableSQLite := exportSnap(recoveredPortableSQLite)
		snapPortableMem := exportSnap(recoveredPortableMem)
		if err := compareCanonicalSnapshots(snapSQLite, snapPortableSQLite, false); err != nil {
			t.Fatalf("v7 migrated SQLite vs portable SQLite recovery diverged: %v", err)
		}
		if err := compareCanonicalSnapshots(snapSQLite, snapPortableMem, true); err != nil {
			t.Fatalf("v7 migrated SQLite vs portable memory recovery diverged: %v", err)
		}

		// Negative control: divergent v7 SQLite vs v7 snapshot must fail closed with invalid_bundle.
		v7DBAlt := createLegacySQLiteV7(t, 1_250_000, 10_000_001)
		bundleAlt := filepath.Join(dir, "legacy-v7-alt.bundle")
		if _, err := Export(ctx, ExportRequest{Source: v7DBAlt, Destination: bundleAlt, AsOf: "2026-06-15"}, pass); err != nil {
			t.Fatalf("Export(legacy v7 alt): %v", err)
		}
		uOrig := unpackBundleForTest(t, bundlePath, pass)
		uAlt := unpackBundleForTest(t, bundleAlt, pass)
		mismatchedV7 := filepath.Join(dir, "mismatched-v7.bundle")
		buildCustomBundleFile(
			t,
			mismatchedV7,
			pass,
			"2026-06-15",
			true,
			uAlt.members[storage.BundleSQLitePath],
			uOrig.members[storage.BundleSnapshotPath],
			uOrig.members[storage.BundleContinuityPacketPath],
			uOrig.members[storage.BundleSpousePacketPath],
			nil,
		)
		if _, err := Verify(ctx, mismatchedV7, pass); CodeOf(err) != ErrorCodeInvalidBundle {
			t.Fatalf("Verify(mismatched v7) = %v, want invalid_bundle", err)
		}
		badV7Out := filepath.Join(dir, "bad-v7-out")
		if _, err := Extract(ctx, mismatchedV7, badV7Out, pass); CodeOf(err) != ErrorCodeInvalidBundle {
			t.Fatalf("Extract(mismatched v7) = %v, want invalid_bundle", err)
		}
		if _, statErr := os.Lstat(badV7Out); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("Extract published destination for mismatched v7 bundle: %v", statErr)
		}
		assertNoScratchEntries(t, dir)
	})

	t.Run("WALModeSQLite_ExtractPublishesExactManifestMembersNoSidecars", func(t *testing.T) {
		if !sqliteEnabled {
			t.Skip("WAL-mode SQLite extraction test requires SQLite build")
		}
		dir := t.TempDir()
		srcDB := filepath.Join(dir, "wal-source.sqlite")
		seedContinuitySource(t, srcDB, 1_250_000, false)
		walSQLiteBytes := createCleanWALSQLite(t, srcDB)

		// Capture matching portable snapshot and rendered packets from the same committed state.
		baseBundle := filepath.Join(dir, "wal-base.bundle")
		if _, err := Export(ctx, ExportRequest{Source: srcDB, Destination: baseBundle, AsOf: "2026-06-15"}, pass); err != nil {
			t.Fatalf("Export(wal base): %v", err)
		}
		u := unpackBundleForTest(t, baseBundle, pass)

		// Package the cleanly closed WAL-mode database directly with its matching portable snapshot.
		walBundle := filepath.Join(dir, "wal-packaged.bundle")
		buildCustomBundleFile(
			t,
			walBundle,
			pass,
			"2026-06-15",
			true,
			walSQLiteBytes,
			u.members[storage.BundleSnapshotPath],
			u.members[storage.BundleContinuityPacketPath],
			u.members[storage.BundleSpousePacketPath],
			nil,
		)

		verReceipt, err := Verify(ctx, walBundle, pass)
		if err != nil {
			t.Fatalf("Verify(WAL bundle): %v", err)
		}
		if verReceipt.SQLiteCheck != SQLiteCheckVerified || verReceipt.PortableRestore != PortableRestoreVerified {
			t.Fatalf("Verify(WAL bundle) receipt = %+v", verReceipt)
		}

		outDir := filepath.Join(dir, "extracted-wal")
		extReceipt, err := Extract(ctx, walBundle, outDir, pass)
		if err != nil {
			t.Fatalf("Extract(WAL bundle): %v", err)
		}
		if extReceipt.SQLiteCheck != SQLiteCheckVerified || extReceipt.PortableRestore != PortableRestoreVerified {
			t.Fatalf("Extract(WAL bundle) receipt = %+v", extReceipt)
		}

		entries, err := os.ReadDir(outDir)
		if err != nil {
			t.Fatalf("ReadDir(outDir): %v", err)
		}
		gotNames := make([]string, len(entries))
		for i, e := range entries {
			gotNames[i] = e.Name()
		}
		wantNames := []string{
			storage.BundleContinuityPacketPath,
			storage.BundleSnapshotPath,
			storage.BundleSQLitePath,
			storage.BundleManifestPath,
			storage.BundleSpousePacketPath,
		}
		slices.Sort(wantNames)
		if !slices.Equal(gotNames, wantNames) {
			t.Fatalf("WAL extraction published unexpected files: got=%v want=%v", gotNames, wantNames)
		}

		// Verify exact member bytes match packaged inputs byte-for-byte.
		wantBodies := map[string][]byte{
			storage.BundleSQLitePath:           walSQLiteBytes,
			storage.BundleSnapshotPath:         u.members[storage.BundleSnapshotPath],
			storage.BundleContinuityPacketPath: u.members[storage.BundleContinuityPacketPath],
			storage.BundleSpousePacketPath:     u.members[storage.BundleSpousePacketPath],
		}
		for name, want := range wantBodies {
			got, err := os.ReadFile(filepath.Join(outDir, name))
			if err != nil {
				t.Fatalf("read extracted %s: %v", name, err)
			}
			if !bytes.Equal(got, want) {
				t.Fatalf("extracted %s bytes differ from packaged archive member", name)
			}
		}
		assertNoScratchEntries(t, dir)
		assertPrivatePermsUnix(t, outDir)
	})

	t.Run("EmptyMemoryStore_CanonicalMissingStart_And_DivergentStartDateRejected", func(t *testing.T) {
		if !sqliteEnabled {
			t.Skip("SQLite-vs-snapshot start-date parity requires SQLite build")
		}
		dir := t.TempDir()
		emptyMem, _ := registerTestMemoryStore(t)

		// 1. Normal empty memory-source round trip keeps history_start canonically absent in both forms.
		emptyBundle := filepath.Join(dir, "empty-mem.bundle")
		expReceipt, err := Export(ctx, ExportRequest{
			Source:      emptyMem,
			Destination: emptyBundle,
			AsOf:        "2026-06-15",
		}, pass)
		if err != nil {
			t.Fatalf("Export(empty memory): %v", err)
		}
		if expReceipt.SQLiteCheck != SQLiteCheckVerified || expReceipt.PortableRestore != PortableRestoreVerified {
			t.Fatalf("Export(empty memory) receipt = %+v", expReceipt)
		}
		if _, err := Verify(ctx, emptyBundle, pass); err != nil {
			t.Fatalf("Verify(empty memory): %v", err)
		}
		outDir := filepath.Join(dir, "extracted-empty")
		if _, err := Extract(ctx, emptyBundle, outDir, pass); err != nil {
			t.Fatalf("Extract(empty memory): %v", err)
		}
		extractedSQLVer, err := storage.Verify(ctx, filepath.Join(outDir, storage.BundleSQLitePath))
		if err != nil {
			t.Fatalf("storage.Verify(extracted empty sqlite): %v", err)
		}
		if extractedSQLVer.Records["history_start"] != 0 {
			t.Fatalf("extracted empty sqlite history_start count = %d, want 0", extractedSQLVer.Records["history_start"])
		}
		reimportedSQL := filepath.Join(dir, "reimported-empty.sqlite")
		if _, err := storage.ImportSnapshotFile(ctx, reimportedSQL, filepath.Join(outDir, storage.BundleSnapshotPath)); err != nil {
			t.Fatalf("ImportSnapshotFile(empty): %v", err)
		}
		reimportedVer, err := storage.Verify(ctx, reimportedSQL)
		if err != nil {
			t.Fatalf("storage.Verify(reimported empty sqlite): %v", err)
		}
		if reimportedVer.Records["history_start"] != 0 {
			t.Fatalf("reimported empty sqlite history_start count = %d, want 0", reimportedVer.Records["history_start"])
		}

		// 2. Pairing empty memory-source snapshot (no start) with a valid SQLite member
		// having history_start.since_ms = 946684800000 (2000-01-01 UTC) must fail closed.
		uEmpty := unpackBundleForTest(t, emptyBundle, pass)
		divergentSQLPath := filepath.Join(dir, "divergent-start.sqlite")
		if err := os.WriteFile(divergentSQLPath, uEmpty.members[storage.BundleSQLitePath], 0o600); err != nil {
			t.Fatalf("write divergentSQLPath: %v", err)
		}
		setSQLiteHistoryStart(t, divergentSQLPath, 946684800000)
		divergentSQLBytes, err := os.ReadFile(divergentSQLPath)
		if err != nil {
			t.Fatalf("read divergentSQLPath: %v", err)
		}

		divergentBundle := filepath.Join(dir, "divergent-start.bundle")
		buildCustomBundleFile(
			t,
			divergentBundle,
			pass,
			"2026-06-15",
			true,
			divergentSQLBytes,
			uEmpty.members[storage.BundleSnapshotPath],
			uEmpty.members[storage.BundleContinuityPacketPath],
			uEmpty.members[storage.BundleSpousePacketPath],
			nil,
		)

		if _, err := Verify(ctx, divergentBundle, pass); CodeOf(err) != ErrorCodeInvalidBundle {
			t.Fatalf("Verify(divergent missing vs populated start) = %v, want invalid_bundle", err)
		}
		badOutDir := filepath.Join(dir, "divergent-start-out")
		if _, err := Extract(ctx, divergentBundle, badOutDir, pass); CodeOf(err) != ErrorCodeInvalidBundle {
			t.Fatalf("Extract(divergent missing vs populated start) = %v, want invalid_bundle", err)
		}
		if _, statErr := os.Lstat(badOutDir); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("Extract published destination on divergent start date: %v", statErr)
		}

		// 3. Two non-empty divergent start dates (946684800000 vs 946684800001) must also fail closed.
		startABundle := filepath.Join(dir, "start-a.bundle")
		if _, err := Export(ctx, ExportRequest{Source: divergentSQLPath, Destination: startABundle, AsOf: "2026-06-15"}, pass); err != nil {
			t.Fatalf("Export(start-a): %v", err)
		}
		uStartA := unpackBundleForTest(t, startABundle, pass)
		setSQLiteHistoryStart(t, divergentSQLPath, 946684800001)
		startBSQLBytes, err := os.ReadFile(divergentSQLPath)
		if err != nil {
			t.Fatalf("read start-b sqlite: %v", err)
		}
		divergentNonEmptyBundle := filepath.Join(dir, "divergent-nonempty-start.bundle")
		buildCustomBundleFile(
			t,
			divergentNonEmptyBundle,
			pass,
			"2026-06-15",
			true,
			startBSQLBytes,
			uStartA.members[storage.BundleSnapshotPath],
			uStartA.members[storage.BundleContinuityPacketPath],
			uStartA.members[storage.BundleSpousePacketPath],
			nil,
		)
		if _, err := Verify(ctx, divergentNonEmptyBundle, pass); CodeOf(err) != ErrorCodeInvalidBundle {
			t.Fatalf("Verify(divergent non-empty start) = %v, want invalid_bundle", err)
		}
		assertNoScratchEntries(t, dir)
	})

	t.Run("RealCrossBuild2x2Exchange", func(t *testing.T) {
		if !sqliteEnabled {
			t.Skip("2x2 cross-build orchestrator runs from default build and invokes real -tags planfi_nosqlite binary")
		}
		goBin, err := exec.LookPath("go")
		if err != nil {
			t.Skip("go binary not found on PATH")
		}
		dir := t.TempDir()
		binName := "continuity_nosqlite.test"
		if runtime.GOOS == "windows" {
			binName += ".exe"
		}
		noSQLiteBin := filepath.Join(dir, binName)
		buildCmd := exec.CommandContext(ctx, goBin, "test", "-c", "-tags", "planfi_nosqlite", "-o", noSQLiteBin, ".")
		if out, err := buildCmd.CombinedOutput(); err != nil {
			t.Fatalf("compile -tags planfi_nosqlite test binary: %v\n%s", err, string(out))
		}

		runNoSQLiteHelper := func(t *testing.T, extraEnv ...string) {
			t.Helper()
			cmd := exec.CommandContext(ctx, noSQLiteBin, "-test.run", "^TestContinuityBundleCrossBuildHelper$", "-test.count=1")
			cmd.Env = append(os.Environ(), extraEnv...)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("planfi_nosqlite helper failed: %v\n%s", err, string(out))
			}
		}

		// Producer 1: real standard build (!planfi_nosqlite) from a real SQLite household.
		srcDB := filepath.Join(dir, "std-source.sqlite")
		seedContinuitySource(t, srcDB, 1_250_000, true)
		stdBundle := filepath.Join(dir, "real-standard.bundle")
		stdExp, err := Export(ctx, ExportRequest{
			Source:      srcDB,
			Destination: stdBundle,
			AsOf:        "2026-06-15",
		}, pass)
		if err != nil {
			t.Fatalf("standard Export: %v", err)
		}
		if stdExp.SQLiteCheck != SQLiteCheckVerified || stdExp.PortableRestore != PortableRestoreVerified {
			t.Fatalf("standard Export receipt = %+v", stdExp)
		}
		uStd := unpackBundleForTest(t, stdBundle, pass)

		// Producer 2: real -tags planfi_nosqlite build from a real memory household.
		taggedBundle := filepath.Join(dir, "real-nosqlite.bundle")
		runNoSQLiteHelper(t,
			"PLANFI_CROSSBUILD_HELPER_MODE=export",
			"PLANFI_CROSSBUILD_OUT="+taggedBundle,
			"PLANFI_CROSSBUILD_PASS="+string(pass),
		)

		// Cell 1: standard producer -> standard reader (verified).
		if r, err := Verify(ctx, stdBundle, pass); err != nil || r.SQLiteCheck != SQLiteCheckVerified || r.PortableRestore != PortableRestoreVerified {
			t.Fatalf("standard -> standard Verify = (%+v, %v)", r, err)
		}
		stdToStdDir := filepath.Join(dir, "extract-std-to-std")
		if r, err := Extract(ctx, stdBundle, stdToStdDir, pass); err != nil || r.SQLiteCheck != SQLiteCheckVerified {
			t.Fatalf("standard -> standard Extract = (%+v, %v)", r, err)
		}

		// Cell 2: standard producer -> real planfi_nosqlite reader (unsupported, SQLite extracted byte-identically).
		stdToTaggedDir := filepath.Join(dir, "extract-std-to-tagged")
		runNoSQLiteHelper(t,
			"PLANFI_CROSSBUILD_HELPER_MODE=verify",
			"PLANFI_CROSSBUILD_IN="+stdBundle,
			"PLANFI_CROSSBUILD_EXTRACT_DIR="+stdToTaggedDir,
			"PLANFI_CROSSBUILD_PASS="+string(pass),
			"PLANFI_CROSSBUILD_WANT_SQLITE_CHECK="+string(SQLiteCheckUnsupported),
		)
		gotTaggedSQLite, err := os.ReadFile(filepath.Join(stdToTaggedDir, storage.BundleSQLitePath))
		if err != nil {
			t.Fatalf("read household.sqlite extracted by planfi_nosqlite reader: %v", err)
		}
		if !bytes.Equal(gotTaggedSQLite, uStd.members[storage.BundleSQLitePath]) {
			t.Fatal("planfi_nosqlite extracted household.sqlite bytes differ from real standard producer output")
		}

		// Cell 3: real planfi_nosqlite producer -> standard reader (omitted, portable snapshot imports cleanly into SQLite).
		if r, err := Verify(ctx, taggedBundle, pass); err != nil || r.SQLiteCheck != SQLiteCheckOmitted || r.PortableRestore != PortableRestoreVerified {
			t.Fatalf("planfi_nosqlite -> standard Verify = (%+v, %v)", r, err)
		}
		taggedToStdDir := filepath.Join(dir, "extract-tagged-to-std")
		if r, err := Extract(ctx, taggedBundle, taggedToStdDir, pass); err != nil || r.SQLiteCheck != SQLiteCheckOmitted {
			t.Fatalf("planfi_nosqlite -> standard Extract = (%+v, %v)", r, err)
		}
		if _, err := os.Lstat(filepath.Join(taggedToStdDir, storage.BundleSQLitePath)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("planfi_nosqlite -> standard unexpectedly extracted household.sqlite: %v", err)
		}
		restoredFromTagged := filepath.Join(dir, "restored-from-tagged.sqlite")
		if _, err := storage.ImportSnapshotFile(ctx, restoredFromTagged, filepath.Join(taggedToStdDir, storage.BundleSnapshotPath)); err != nil {
			t.Fatalf("ImportSnapshotFile(planfi_nosqlite bundle -> sqlite): %v", err)
		}
		if _, err := storage.Verify(ctx, restoredFromTagged); err != nil {
			t.Fatalf("storage.Verify(restored from planfi_nosqlite bundle): %v", err)
		}

		// Cell 4: real planfi_nosqlite producer -> real planfi_nosqlite reader (omitted).
		taggedToTaggedDir := filepath.Join(dir, "extract-tagged-to-tagged")
		runNoSQLiteHelper(t,
			"PLANFI_CROSSBUILD_HELPER_MODE=verify",
			"PLANFI_CROSSBUILD_IN="+taggedBundle,
			"PLANFI_CROSSBUILD_EXTRACT_DIR="+taggedToTaggedDir,
			"PLANFI_CROSSBUILD_PASS="+string(pass),
			"PLANFI_CROSSBUILD_WANT_SQLITE_CHECK="+string(SQLiteCheckOmitted),
		)
		if _, err := os.Lstat(filepath.Join(taggedToTaggedDir, storage.BundleSQLitePath)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("planfi_nosqlite -> planfi_nosqlite unexpectedly extracted household.sqlite: %v", err)
		}

		assertNoScratchEntries(t, dir)
		assertPoisonUntouched(t)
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

	t.Run("CollidingHistoryKeys_RejectedWithoutPublishing", func(t *testing.T) {
		dir := t.TempDir()

		// 1. Seed a memory store containing colliding v1/history keys ("1" and
		// "00000000000000000001") that would map to the same SQLite integer seq=1.
		// Export must refuse to certify a lossy SQLite restore.
		badMemTarget, badMem := registerTestMemoryStore(t)
		seedContinuitySource(t, badMemTarget, 1_250_000, false)
		if err := badMem.Update(ctx, func(w household.Writer) error {
			if err := w.Put(storage.K("history", "1"), []byte(`{"actor":"local","at_ms":1700000000001,"id":"@cash","new_payload":"{\"cash_cents\":1250000,\"as_of\":\"2026-05-01\"}","old_payload":null}`)); err != nil {
				return err
			}
			return w.Put(storage.K("history", "00000000000000000001"), []byte(`{"actor":"local","at_ms":1700000000999,"id":"@cash","new_payload":"{\"cash_cents\":1250000,\"as_of\":\"2026-05-01\"}","old_payload":null}`))
		}); err != nil {
			t.Fatalf("seed colliding history keys: %v", err)
		}
		if _, err := Export(ctx, ExportRequest{
			Source:      badMemTarget,
			Destination: filepath.Join(dir, "colliding-export.bundle"),
			AsOf:        "2026-06-15",
		}, pass); err == nil {
			t.Fatal("Export accepted colliding non-canonical v1/history keys, want error")
		}

		// 2. Construct an authenticated bundle whose checksummed household-snapshot.json
		// carries both "1" and "00000000000000000001" history rows while household.sqlite
		// (when SQLite is enabled) holds only the collapsed 1-row plan_history table.
		// Both Verify and Extract must fail closed with invalid_bundle and leave dest absent.
		goodMemTarget, _ := registerTestMemoryStore(t)
		seedContinuitySource(t, goodMemTarget, 1_250_000, false)
		goodBundle := filepath.Join(dir, "good-base.bundle")
		if _, err := Export(ctx, ExportRequest{
			Source:      goodMemTarget,
			Destination: goodBundle,
			AsOf:        "2026-06-15",
		}, pass); err != nil {
			t.Fatalf("Export(good base): %v", err)
		}
		uGood := unpackBundleForTest(t, goodBundle, pass)

		var badSnapBuf bytes.Buffer
		if _, err := storage.ExportSnapshot(ctx, badMemTarget, &badSnapBuf); err != nil {
			t.Fatalf("ExportSnapshot(badMem): %v", err)
		}

		collidingBundle := filepath.Join(dir, "colliding-history.bundle")
		buildCustomBundleFile(
			t,
			collidingBundle,
			pass,
			"2026-06-15",
			uGood.manifest.SQLiteIncluded,
			uGood.members[storage.BundleSQLitePath],
			badSnapBuf.Bytes(),
			uGood.members[storage.BundleContinuityPacketPath],
			uGood.members[storage.BundleSpousePacketPath],
			nil,
		)

		if _, err := Verify(ctx, collidingBundle, pass); CodeOf(err) != ErrorCodeInvalidBundle {
			t.Fatalf("Verify(colliding history keys) error = %v (code=%q), want %q", err, CodeOf(err), ErrorCodeInvalidBundle)
		}
		destDir := filepath.Join(dir, "colliding-out")
		if _, err := Extract(ctx, collidingBundle, destDir, pass); CodeOf(err) != ErrorCodeInvalidBundle {
			t.Fatalf("Extract(colliding history keys) error = %v (code=%q), want %q", err, CodeOf(err), ErrorCodeInvalidBundle)
		}
		if _, statErr := os.Lstat(destDir); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("Extract published destination on colliding history keys: statErr=%v", statErr)
		}
		assertNoScratchEntries(t, dir)
	})

	t.Run("LegacySQLiteV7_SubcentQuote_And_AdjacentPriceDisagreement", func(t *testing.T) {
		if !sqliteEnabled {
			t.Skip("legacy SQLite v7 subcent quote test requires SQLite build")
		}
		dir := t.TempDir()

		// 1. Subcent quotes where SQLite 013.sql formats scientific notation ("1.0e-05",
		// "1.0e-07") while portable Go backfill formats decimal/short notation ("0.00001",
		// "1e-7") must verify and extract cleanly with both checks verified.
		for _, tc := range []struct {
			name             string
			price            float64
			wantSQLiteToken  string
			wantBackfillText string
		}{
			{
				name:             "one_hundred_thousandth",
				price:            0.00001,
				wantSQLiteToken:  `"price_usd":1.0e-05`,
				wantBackfillText: `"price_usd":0.00001`,
			},
			{
				name:             "ten_millionth",
				price:            0.0000001,
				wantSQLiteToken:  `"price_usd":1.0e-07`,
				wantBackfillText: `"price_usd":1e-7`,
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				subDir := t.TempDir()
				v7DB := createLegacySQLiteV7WithQuotePrice(t, 1_250_000, 10_000_000, tc.price)
				bundlePath := filepath.Join(subDir, "legacy-v7-subcent.bundle")
				if _, err := Export(ctx, ExportRequest{
					Source:      v7DB,
					Destination: bundlePath,
					AsOf:        "2026-06-15",
				}, pass); err != nil {
					t.Fatalf("Export(v7 subcent %.8f): %v", tc.price, err)
				}

				verReceipt, err := Verify(ctx, bundlePath, pass)
				if err != nil {
					t.Fatalf("Verify(v7 subcent %.8f): %v", tc.price, err)
				}
				if verReceipt.SQLiteCheck != SQLiteCheckVerified || verReceipt.PortableRestore != PortableRestoreVerified {
					t.Fatalf("Verify(v7 subcent) receipt = %+v", verReceipt)
				}

				outDir := filepath.Join(subDir, "extracted")
				extReceipt, err := Extract(ctx, bundlePath, outDir, pass)
				if err != nil {
					t.Fatalf("Extract(v7 subcent %.8f): %v", tc.price, err)
				}
				if extReceipt.SQLiteCheck != SQLiteCheckVerified || extReceipt.PortableRestore != PortableRestoreVerified {
					t.Fatalf("Extract(v7 subcent) receipt = %+v", extReceipt)
				}

				// Confirm both actual recovery paths produce the distinct raw 013.sql vs Go
				// JSON spellings and still pass exact canonical parity.
				recoveredSQLite := filepath.Join(subDir, "recovered-sqlite.sqlite")
				rawSQL, err := os.ReadFile(filepath.Join(outDir, storage.BundleSQLitePath))
				if err != nil {
					t.Fatalf("read extracted sqlite: %v", err)
				}
				if err := os.WriteFile(recoveredSQLite, rawSQL, 0o600); err != nil {
					t.Fatalf("write recovered sqlite: %v", err)
				}
				db, err := storage.Open(ctx, recoveredSQLite)
				if err != nil {
					t.Fatalf("storage.Open(recovered v7): %v", err)
				}
				var sqlEnv string
				if err := db.QueryRow("SELECT envelope_json FROM quote_observation WHERE symbol='VTI' AND revision=1").Scan(&sqlEnv); err != nil {
					_ = db.Close()
					t.Fatalf("query migrated quote_observation: %v", err)
				}
				_ = db.Close()
				if !strings.Contains(sqlEnv, tc.wantSQLiteToken) {
					t.Fatalf("migrated 013.sql quote_observation envelope = %s, expected %s", sqlEnv, tc.wantSQLiteToken)
				}

				recoveredPortable := filepath.Join(subDir, "recovered-portable.sqlite")
				if _, err := storage.ImportSnapshotFile(ctx, recoveredPortable, filepath.Join(outDir, storage.BundleSnapshotPath)); err != nil {
					t.Fatalf("ImportSnapshotFile(v7 subcent): %v", err)
				}
				pDB, err := storage.Open(ctx, recoveredPortable)
				if err != nil {
					t.Fatalf("storage.Open(portable): %v", err)
				}
				var portEnv string
				if err := pDB.QueryRow("SELECT envelope_json FROM quote_observation WHERE symbol='VTI' AND revision=1").Scan(&portEnv); err != nil {
					_ = pDB.Close()
					t.Fatalf("query portable quote_observation: %v", err)
				}
				_ = pDB.Close()
				if !strings.Contains(portEnv, tc.wantBackfillText) {
					t.Fatalf("portable backfill quote_observation envelope = %s, expected %s", portEnv, tc.wantBackfillText)
				}
				assertNoScratchEntries(t, subDir)
			})
		}

		// 2. Negative control: adjacent genuinely different subcent prices (0.00001 vs
		// 0.000011 and 0.0000101) must still fail closed with invalid_bundle and publish
		// nothing, both when comparing v7-vs-v7 and when comparing a v7 SQLite member
		// against a current-schema snapshot with a modified quote_obs envelope.
		v7Base := createLegacySQLiteV7WithQuotePrice(t, 1_250_000, 10_000_000, 0.00001)
		baseBundle := filepath.Join(dir, "v7-00001.bundle")
		if _, err := Export(ctx, ExportRequest{Source: v7Base, Destination: baseBundle, AsOf: "2026-06-15"}, pass); err != nil {
			t.Fatalf("Export(v7 0.00001): %v", err)
		}
		uBase := unpackBundleForTest(t, baseBundle, pass)

		for _, adjPrice := range []float64{0.000011, 0.0000101} {
			v7Adj := createLegacySQLiteV7WithQuotePrice(t, 1_250_000, 10_000_000, adjPrice)
			adjBundle := filepath.Join(dir, fmt.Sprintf("v7-%.7f.bundle", adjPrice))
			if _, err := Export(ctx, ExportRequest{Source: v7Adj, Destination: adjBundle, AsOf: "2026-06-15"}, pass); err != nil {
				t.Fatalf("Export(v7 %.7f): %v", adjPrice, err)
			}
			uAdj := unpackBundleForTest(t, adjBundle, pass)

			mismatchPath := filepath.Join(dir, fmt.Sprintf("v7-mismatch-%.7f.bundle", adjPrice))
			buildCustomBundleFile(
				t,
				mismatchPath,
				pass,
				"2026-06-15",
				true,
				uBase.members[storage.BundleSQLitePath],
				uAdj.members[storage.BundleSnapshotPath],
				uBase.members[storage.BundleContinuityPacketPath],
				uBase.members[storage.BundleSpousePacketPath],
				nil,
			)
			if _, err := Verify(ctx, mismatchPath, pass); CodeOf(err) != ErrorCodeInvalidBundle {
				t.Fatalf("Verify(v7 0.00001 vs %.7f) = %v, want invalid_bundle", adjPrice, err)
			}
			badOut := filepath.Join(dir, fmt.Sprintf("v7-mismatch-out-%.7f", adjPrice))
			if _, err := Extract(ctx, mismatchPath, badOut, pass); CodeOf(err) != ErrorCodeInvalidBundle {
				t.Fatalf("Extract(v7 0.00001 vs %.7f) = %v, want invalid_bundle", adjPrice, err)
			}
			if _, statErr := os.Lstat(badOut); !errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("Extract published destination on adjacent price mismatch %.7f: %v", adjPrice, statErr)
			}
		}

		// Also verify a v7 SQLite member (0.00001) paired with a current-schema snapshot
		// whose quote row matches 0.00001 but whose quote_obs envelope has 0.000011 fails.
		importedBaseSQL := filepath.Join(dir, "imported-base.sqlite")
		if _, err := storage.ImportSnapshot(ctx, importedBaseSQL, bytes.NewReader(uBase.members[storage.BundleSnapshotPath])); err != nil {
			t.Fatalf("ImportSnapshot(base): %v", err)
		}
		tamperedDB := openRawSQLiteForTest(t, importedBaseSQL)
		var origEnv string
		if err := tamperedDB.QueryRow("SELECT envelope_json FROM quote_observation WHERE symbol='VTI' AND revision=1").Scan(&origEnv); err != nil {
			t.Fatalf("read quote_observation: %v", err)
		}
		tamperedEnv := strings.Replace(origEnv, `"price_usd":0.00001`, `"price_usd":0.000011`, 1)
		if tamperedEnv == origEnv {
			t.Fatalf("expected quote_observation envelope %s to contain 0.00001", origEnv)
		}
		if _, err := tamperedDB.Exec("UPDATE quote_observation SET envelope_json = ? WHERE symbol='VTI' AND revision=1", tamperedEnv); err != nil {
			t.Fatalf("update quote_observation: %v", err)
		}
		var tamperedSnapBuf bytes.Buffer
		if _, err := storage.ExportSnapshot(ctx, importedBaseSQL, &tamperedSnapBuf); err != nil {
			t.Fatalf("ExportSnapshot(tampered quote_obs): %v", err)
		}
		tamperedObsBundle := filepath.Join(dir, "v7-tampered-quote-obs.bundle")
		buildCustomBundleFile(
			t,
			tamperedObsBundle,
			pass,
			"2026-06-15",
			true,
			uBase.members[storage.BundleSQLitePath],
			tamperedSnapBuf.Bytes(),
			uBase.members[storage.BundleContinuityPacketPath],
			uBase.members[storage.BundleSpousePacketPath],
			nil,
		)
		if _, err := Verify(ctx, tamperedObsBundle, pass); CodeOf(err) != ErrorCodeInvalidBundle {
			t.Fatalf("Verify(tampered quote_obs 0.000011) = %v, want invalid_bundle", err)
		}
		tamperedOut := filepath.Join(dir, "v7-tampered-quote-obs-out")
		if _, err := Extract(ctx, tamperedObsBundle, tamperedOut, pass); CodeOf(err) != ErrorCodeInvalidBundle {
			t.Fatalf("Extract(tampered quote_obs 0.000011) = %v, want invalid_bundle", err)
		}
		if _, statErr := os.Lstat(tamperedOut); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("Extract published destination on tampered quote_obs: %v", statErr)
		}
		assertNoScratchEntries(t, dir)
	})

	t.Run("CanonicalDecimalNumber_ExactEquivalenceAndDistinctness", func(t *testing.T) {
		samePairs := [][2]string{
			{"0.00001", "1.0e-05"},
			{"0.00001", "1e-5"},
			{"0.00001000", "1.000e-05"},
			{"0.0000001", "1.0e-07"},
			{"80", "80.0"},
			{"80", "8e+01"},
			{"0", "-0.0"},
			{"0.000", "0e-9"},
			{"285.5", "285.500"},
		}
		for _, pair := range samePairs {
			a, err := canonicalizeDecimalNumber(json.Number(pair[0]))
			if err != nil {
				t.Fatalf("canonicalizeDecimalNumber(%q): %v", pair[0], err)
			}
			b, err := canonicalizeDecimalNumber(json.Number(pair[1]))
			if err != nil {
				t.Fatalf("canonicalizeDecimalNumber(%q): %v", pair[1], err)
			}
			if a != b {
				t.Fatalf("canonicalizeDecimalNumber(%q)=%q != canonicalizeDecimalNumber(%q)=%q", pair[0], a, pair[1], b)
			}
		}

		diffPairs := [][2]string{
			{"0.00001", "0.000011"},
			{"0.00001", "0.0000101"},
			{"0.00001", "0.00001000000000000001"},
			{"0.00001", "-0.00001"},
			{"1.0e-05", "1.1e-05"},
			{"100000000000000000001", "100000000000000000002"},
		}
		for _, pair := range diffPairs {
			a, err := canonicalizeDecimalNumber(json.Number(pair[0]))
			if err != nil {
				t.Fatalf("canonicalizeDecimalNumber(%q): %v", pair[0], err)
			}
			b, err := canonicalizeDecimalNumber(json.Number(pair[1]))
			if err != nil {
				t.Fatalf("canonicalizeDecimalNumber(%q): %v", pair[1], err)
			}
			if a == b {
				t.Fatalf("canonicalizeDecimalNumber(%q) and (%q) unexpectedly collapsed to %q", pair[0], pair[1], a)
			}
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

// TestContinuityBundleCrossBuildHelper is invoked as a subprocess by
// TestContinuityBundleMatrix/RealCrossBuild2x2Exchange using a real
// -tags planfi_nosqlite compiled test binary to exchange genuine encrypted
// bundles across both build tags.
func TestContinuityBundleCrossBuildHelper(t *testing.T) {
	mode := os.Getenv("PLANFI_CROSSBUILD_HELPER_MODE")
	if mode == "" {
		return
	}
	ctx := t.Context()
	pass := []byte(os.Getenv("PLANFI_CROSSBUILD_PASS"))
	if len(pass) == 0 {
		t.Fatal("PLANFI_CROSSBUILD_PASS is required")
	}

	switch mode {
	case "export":
		outPath := os.Getenv("PLANFI_CROSSBUILD_OUT")
		memTarget, _ := registerTestMemoryStore(t)
		seedContinuitySource(t, memTarget, 1_250_000, true)
		receipt, err := Export(ctx, ExportRequest{
			Source:      memTarget,
			Destination: outPath,
			AsOf:        "2026-06-15",
		}, pass)
		if err != nil {
			t.Fatalf("helper Export: %v", err)
		}
		wantCheck := SQLiteCheckOmitted
		if sqliteEnabled {
			wantCheck = SQLiteCheckVerified
		}
		if receipt.SQLiteCheck != wantCheck || receipt.PortableRestore != PortableRestoreVerified || !receipt.Encrypted {
			t.Fatalf("helper Export receipt = %+v, want sqliteCheck=%q", receipt, wantCheck)
		}
	case "verify":
		inPath := os.Getenv("PLANFI_CROSSBUILD_IN")
		extractDir := os.Getenv("PLANFI_CROSSBUILD_EXTRACT_DIR")
		wantCheck := SQLiteCheckStatus(os.Getenv("PLANFI_CROSSBUILD_WANT_SQLITE_CHECK"))
		verReceipt, err := Verify(ctx, inPath, pass)
		if err != nil {
			t.Fatalf("helper Verify: %v", err)
		}
		if verReceipt.SQLiteCheck != wantCheck || verReceipt.PortableRestore != PortableRestoreVerified || !verReceipt.Encrypted || verReceipt.AsOf != "2026-06-15" {
			t.Fatalf("helper Verify receipt = %+v, want sqliteCheck=%q", verReceipt, wantCheck)
		}
		extReceipt, err := Extract(ctx, inPath, extractDir, pass)
		if err != nil {
			t.Fatalf("helper Extract: %v", err)
		}
		if extReceipt != verReceipt {
			t.Fatalf("helper Extract receipt = %+v, want %+v", extReceipt, verReceipt)
		}
		assertPrivatePermsUnix(t, extractDir)
		assertNoScratchEntries(t, filepath.Dir(extractDir))
	default:
		t.Fatalf("unknown PLANFI_CROSSBUILD_HELPER_MODE %q", mode)
	}
}
