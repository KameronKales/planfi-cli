package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/internal/storage"
	"github.com/KameronKales/planfi-cli/planning"
)

func mustUTCTime(t *testing.T, ts string) time.Time {
	t.Helper()
	parsed, err := time.Parse(time.RFC3339Nano, ts)
	if err != nil {
		t.Fatalf("parse timestamp %q: %v", ts, err)
	}
	return parsed.UTC()
}

// TestAsOfThreeBackends verifies worked boundary cases T-1 through T-5,
// HouseholdSnapshotAsOf (including v1/valuation investment accounts), and
// HouseholdState hot-path consistency identically across memory, sqlite, and postgres.
func TestAsOfThreeBackends(t *testing.T) {
	ctx := t.Context()

	type backendSnapshot struct {
		T1a       []planning.HSAReceiptRecord
		T1b       []planning.HSAReceiptRecord
		T1c       []planning.HSAReceiptRecord
		T2a       []planning.HSAReceiptRecord
		T2b       []planning.HSAReceiptRecord
		T2c       []planning.HSAReceiptRecord
		T3a       []planning.QuoteObservation
		T3b       []planning.QuoteObservation
		T3c       []planning.QuoteObservation
		T4Before  planning.VersionedEnvelope[map[string]string]
		T4Tomb    planning.VersionedEnvelope[map[string]string]
		T5Upcast  planning.VersionedEnvelope[map[string]any]
		Snap2025  planning.HouseholdAsOfSnapshot
		Snap2026  planning.HouseholdAsOfSnapshot
		CurrState planning.HouseholdState
	}

	var baselineJSON []byte

	for _, backend := range []string{"memory", "sqlite", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			var (
				st  household.Store
				err error
			)
			switch backend {
			case "memory":
				st = memory.New()
			case "sqlite":
				target := filepath.Join(t.TempDir(), "as-of-parity.sqlite")
				st, err = storage.OpenStore(ctx, target)
				if err != nil && strings.Contains(err.Error(), "SQLite") {
					t.Skip(err)
				}
			case "postgres":
				target := disposablePostgres(t)
				st, err = storage.OpenStore(ctx, target)
			}
			if err != nil {
				t.Fatalf("OpenStore(%s): %v", backend, err)
			}
			h, err := planning.WithStore(st)
			if err != nil {
				st.Close()
				t.Fatalf("WithStore(%s): %v", backend, err)
			}
			defer h.Close()

			// Seed HSA account + T-1/T-2 HSA receipt revisions using exact worked dates/amounts.
			if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
				Account: planning.InvestmentAccount{
					ID:          "hsa-main",
					Name:        "Family HSA",
					Owners:      []string{"Alex"},
					Institution: "Example HSA",
					Kind:        "hsa",
					OpenedOn:    "2024-01-01",
					AsOf:        "2025-12-31",
					Balance:     planning.KnownBalance(planning.USDFromCents(450000)),
				},
			}); err != nil {
				t.Fatalf("SaveInvestmentAccount(hsa): %v", err)
			}

			writeHSARev := func(rev int64, effectiveAt string, recordedAt time.Time, r planning.HSAReceipt) {
				payload, err := json.Marshal(r)
				if err != nil {
					t.Fatal(err)
				}
				curBytes, err := json.Marshal(struct {
					Revision int64  `json:"revision"`
					Document string `json:"receipt_json"`
				}{Revision: rev, Document: string(payload)})
				if err != nil {
					t.Fatal(err)
				}
				if err := st.Update(ctx, func(tx household.Writer) error {
					return storage.WriteDual(tx, storage.DualWriteRequest{
						CurrentCollection:  "v1/hsareceipt",
						RevisionCollection: "v1/hsareceipt_rev",
						EntityParts:        []string{r.ID},
						CurrentValue:       curBytes,
						SchemaVersion:      1,
						Revision:           rev,
						EffectiveAt:        effectiveAt,
						RecordedAt:         recordedAt,
						Payload:            payload,
					})
				}); err != nil {
					t.Fatalf("write HSA rev %d: %v", rev, err)
				}
			}

			writeHSARev(1, "2024-05-10", mustUTCTime(t, "2024-05-12T10:00:00Z"), planning.HSAReceipt{
				ID:           "hsa-dental-1",
				HSAAccountID: "hsa-main",
				ServiceDate:  "2024-05-10",
				Provider:     "Example Dental",
				Amount:       planning.USDFromCents(51237),
			})
			writeHSARev(2, "2026-02-01", mustUTCTime(t, "2026-02-02T08:00:00Z"), planning.HSAReceipt{
				ID:               "hsa-dental-1",
				HSAAccountID:     "hsa-main",
				ServiceDate:      "2024-05-10",
				Provider:         "Example Dental",
				Amount:           planning.USDFromCents(51237),
				ReimbursedAmount: planning.USDFromCents(20012),
				ReimbursedOn:     "2026-02-01",
			})

			var res backendSnapshot
			if res.T1a, err = h.HSAReceiptsAsOf(ctx, planning.AsOfQuery{EffectiveDate: "2024-05-09"}, planning.HSAReceiptFilter{}); err != nil || len(res.T1a) != 0 {
				t.Fatalf("T-1(a): (%+v, %v)", res.T1a, err)
			}
			if res.T1b, err = h.HSAReceiptsAsOf(ctx, planning.AsOfQuery{EffectiveDate: "2025-12-31"}, planning.HSAReceiptFilter{}); err != nil || len(res.T1b) != 1 || res.T1b[0].UnreimbursedAmount.Cents() != 51237 {
				t.Fatalf("T-1(b): (%+v, %v)", res.T1b, err)
			}
			if res.T1c, err = h.HSAReceiptsAsOf(ctx, planning.AsOfQuery{EffectiveDate: "2026-02-01"}, planning.HSAReceiptFilter{}); err != nil || len(res.T1c) != 1 || res.T1c[0].UnreimbursedAmount.Cents() != 31225 {
				t.Fatalf("T-1(c): (%+v, %v)", res.T1c, err)
			}

			// T-2 retroactive correction Rev 3.
			writeHSARev(3, "2024-05-10", mustUTCTime(t, "2026-03-15T12:00:00Z"), planning.HSAReceipt{
				ID:           "hsa-dental-1",
				HSAAccountID: "hsa-main",
				ServiceDate:  "2024-05-10",
				Provider:     "Example Dental",
				Amount:       planning.USDFromCents(54000),
			})
			cutoffT2a := mustUTCTime(t, "2026-01-01T00:00:00Z")
			if res.T2a, err = h.HSAReceiptsAsOf(ctx, planning.AsOfQuery{EffectiveDate: "2025-12-31", RecordedCutoff: &cutoffT2a}, planning.HSAReceiptFilter{}); err != nil || len(res.T2a) != 1 || res.T2a[0].UnreimbursedAmount.Cents() != 51237 {
				t.Fatalf("T-2(a): (%+v, %v)", res.T2a, err)
			}
			if res.T2b, err = h.HSAReceiptsAsOf(ctx, planning.AsOfQuery{EffectiveDate: "2025-12-31"}, planning.HSAReceiptFilter{}); err != nil || len(res.T2b) != 1 || res.T2b[0].UnreimbursedAmount.Cents() != 54000 {
				t.Fatalf("T-2(b): (%+v, %v)", res.T2b, err)
			}
			if res.T2c, err = h.HSAReceiptsAsOf(ctx, planning.AsOfQuery{EffectiveDate: "2026-03-20"}, planning.HSAReceiptFilter{}); err != nil || len(res.T2c) != 1 || res.T2c[0].UnreimbursedAmount.Cents() != 31225 {
				t.Fatalf("T-2(c): (%+v, %v)", res.T2c, err)
			}

			// T-3 quotes via SaveQuotes + rejected stale quote.
			p1, _ := planning.ParseUnitPrice("250.125")
			p2, _ := planning.ParseUnitPrice("294.75")
			pStale, _ := planning.ParseUnitPrice("260.00")
			if _, err := h.SaveQuotes(ctx, []planning.QuoteObservation{{Symbol: "SYNTH-US", Price: p1, AsOf: mustUTCTime(t, "2025-12-31T21:00:00Z"), Source: "feed"}}); err != nil {
				t.Fatal(err)
			}
			if _, err := h.SaveQuotes(ctx, []planning.QuoteObservation{{Symbol: "SYNTH-US", Price: p2, AsOf: mustUTCTime(t, "2026-06-15T20:00:00Z"), Source: "feed"}}); err != nil {
				t.Fatal(err)
			}
			if _, err := h.SaveQuotes(ctx, []planning.QuoteObservation{{Symbol: "SYNTH-US", Price: pStale, AsOf: mustUTCTime(t, "2026-03-01T20:00:00Z"), Source: "feed"}}); !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("stale quote err = %v, want ErrInvalidInput", err)
			}
			if res.T3a, err = h.QuotesAsOf(ctx, planning.AsOfQuery{EffectiveDate: "2025-12-31"}, []string{"SYNTH-US"}); err != nil || len(res.T3a) != 1 || res.T3a[0].Price.String() != "250.125" {
				t.Fatalf("T-3(a): (%+v, %v)", res.T3a, err)
			}
			if res.T3b, err = h.QuotesAsOf(ctx, planning.AsOfQuery{EffectiveDate: "2026-06-14"}, []string{"SYNTH-US"}); err != nil || len(res.T3b) != 1 || res.T3b[0].Price.String() != "250.125" {
				t.Fatalf("T-3(b): (%+v, %v)", res.T3b, err)
			}
			if res.T3c, err = h.QuotesAsOf(ctx, planning.AsOfQuery{EffectiveDate: "2026-06-15"}, []string{"SYNTH-US"}); err != nil || len(res.T3c) != 1 || res.T3c[0].Price.String() != "294.75" {
				t.Fatalf("T-3(c): (%+v, %v)", res.T3c, err)
			}

			// T-4 tombstone lifecycle on v1/currency_rev (exists across memory, sqlite, postgres).
			if err := st.Update(ctx, func(tx household.Writer) error {
				doc1 := json.RawMessage(`{"amount":"1000.00"}`)
				cur1, _ := json.Marshal(struct {
					Document string `json:"document"`
				}{Document: string(doc1)})
				if err := storage.WriteDual(tx, storage.DualWriteRequest{
					CurrentCollection:  "v1/currency",
					RevisionCollection: "v1/currency_rev",
					EntityParts:        []string{"t4", "e1"},
					CurrentValue:       cur1,
					SchemaVersion:      1,
					Revision:           1,
					EffectiveAt:        "2025-01-01",
					RecordedAt:         mustUTCTime(t, "2025-01-01T00:00:00Z"),
					Payload:            doc1,
				}); err != nil {
					return err
				}
				return storage.TombstoneDual(tx, storage.DualWriteRequest{
					CurrentCollection:  "v1/currency",
					RevisionCollection: "v1/currency_rev",
					EntityParts:        []string{"t4", "e1"},
					SchemaVersion:      1,
					Revision:           2,
					EffectiveAt:        "2026-01-01",
					RecordedAt:         mustUTCTime(t, "2026-01-01T00:00:00Z"),
				})
			}); err != nil {
				t.Fatalf("T-4 setup: %v", err)
			}

			// T-5 v1->v2 upcaster and v3 fail-closed on v1/currency_rev.
			if err := st.Update(ctx, func(tx household.Writer) error {
				docV1 := json.RawMessage(`{"amount":"123.45"}`)
				curV1, _ := json.Marshal(struct {
					Document string `json:"document"`
				}{Document: string(docV1)})
				if err := storage.WriteDual(tx, storage.DualWriteRequest{
					CurrentCollection:  "v1/currency",
					RevisionCollection: "v1/currency_rev",
					EntityParts:        []string{"t5", "v1"},
					CurrentValue:       curV1,
					SchemaVersion:      1,
					Revision:           1,
					EffectiveAt:        "2025-01-01",
					RecordedAt:         mustUTCTime(t, "2025-01-01T00:00:00Z"),
					Payload:            docV1,
				}); err != nil {
					return err
				}
				docV3 := json.RawMessage(`{"amount":"999.00"}`)
				curV3, _ := json.Marshal(struct {
					Document string `json:"document"`
				}{Document: string(docV3)})
				return storage.WriteDual(tx, storage.DualWriteRequest{
					CurrentCollection:  "v1/currency",
					RevisionCollection: "v1/currency_rev",
					EntityParts:        []string{"t5", "v3"},
					CurrentValue:       curV3,
					SchemaVersion:      3,
					Revision:           1,
					EffectiveAt:        "2025-01-01",
					RecordedAt:         mustUTCTime(t, "2025-01-01T00:00:00Z"),
					Payload:            docV3,
				})
			}); err != nil {
				t.Fatalf("T-5 setup: %v", err)
			}

			upcasters := map[int]planning.UpcasterFunc{
				1: func(raw json.RawMessage) (json.RawMessage, error) {
					var m map[string]any
					if err := json.Unmarshal(raw, &m); err != nil {
						return nil, err
					}
					m["basisCents"] = 12345
					return json.Marshal(m)
				},
			}

			if err := st.View(ctx, func(r household.Reader) error {
				if res.T4Before, err = planning.ReadAsOf[map[string]string](r, "v1/currency_rev", []string{"t4", "e1"}, planning.AsOfQuery{EffectiveDate: "2025-12-31"}, 1, nil); err != nil || res.T4Before.Payload["amount"] != "1000.00" {
					t.Fatalf("T-4(a): (%+v, %v)", res.T4Before, err)
				}
				if _, err := planning.ReadAsOf[map[string]string](r, "v1/currency_rev", []string{"t4", "e1"}, planning.AsOfQuery{EffectiveDate: "2026-01-01"}, 1, nil); !errors.Is(err, household.ErrNotFound) {
					t.Fatalf("T-4(b) err = %v, want ErrNotFound", err)
				}
				if res.T4Tomb, err = planning.ReadAsOf[map[string]string](r, "v1/currency_rev", []string{"t4", "e1"}, planning.AsOfQuery{EffectiveDate: "2026-01-01", IncludeTombstoned: true}, 1, nil); err != nil || res.T4Tomb.Status != planning.EnvelopeStatusTombstoned {
					t.Fatalf("T-4(c): (%+v, %v)", res.T4Tomb, err)
				}
				if res.T5Upcast, err = planning.ReadAsOf[map[string]any](r, "v1/currency_rev", []string{"t5", "v1"}, planning.AsOfQuery{EffectiveDate: "2025-06-01"}, 2, upcasters); err != nil || res.T5Upcast.SchemaVersion != 2 || res.T5Upcast.Payload["basisCents"] != float64(12345) {
					t.Fatalf("T-5 v1->v2: (%+v, %v)", res.T5Upcast, err)
				}
				if _, err := planning.ReadAsOf[map[string]any](r, "v1/currency_rev", []string{"t5", "v3"}, planning.AsOfQuery{EffectiveDate: "2025-06-01"}, 2, upcasters); !errors.Is(err, planning.ErrUnsupportedSchemaVersion) {
					t.Fatalf("T-5 v3 ReadAsOf err = %v, want ErrUnsupportedSchemaVersion", err)
				}
				if _, err := planning.ScanAsOf[map[string]any](r, "v1/currency_rev", []string{"t5"}, planning.AsOfQuery{EffectiveDate: "2025-06-01"}, 2, upcasters); !errors.Is(err, planning.ErrUnsupportedSchemaVersion) {
					t.Fatalf("T-5 v3 ScanAsOf err = %v, want ErrUnsupportedSchemaVersion", err)
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}

			// Scenario + equity grant + real estate property + investment account valuation for HouseholdSnapshotAsOf.
			sampleRaw, err := os.ReadFile(filepath.Join("..", "..", "examples", "plan.json"))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := h.CreateScenarioDocument(ctx, "base", sampleRaw); err != nil {
				t.Fatal(err)
			}
			// Pin scenario rev 1 effectiveAt/recordedAt deterministically for cross-backend comparison.
			if err := st.Update(ctx, func(tx household.Writer) error {
				rows, err := tx.Scan("v1/scenario_rev", household.ScanOptions{Prefix: []string{"base"}})
				if err != nil || len(rows) != 1 {
					return errors.New("expected 1 scenario rev row")
				}
				var rec storage.RevisionRecord
				if err := json.Unmarshal(rows[0].Value, &rec); err != nil {
					return err
				}
				var env storage.VersionedEnvelope[storage.ScenarioRevisionPayload]
				if err := json.Unmarshal([]byte(rec.Envelope), &env); err != nil {
					return err
				}
				env.EffectiveAt = "2025-01-01"
				env.RecordedAt = "2025-01-01T00:00:00Z"
				enc, err := storage.EncodeEnvelope(env)
				if err != nil {
					return err
				}
				rec.Envelope = string(enc)
				b, err := json.Marshal(rec)
				if err != nil {
					return err
				}
				return tx.Put(household.Key{Collection: "v1/scenario_rev", Parts: rows[0].Parts}, b)
			}); err != nil {
				t.Fatal(err)
			}

			shares, _ := planning.ParseShareQuantity("100")
			if _, err := h.SaveEquityGrant(ctx, planning.SaveEquityGrantRequest{
				Grant: planning.EquityGrant{
					ID:          "rsu-2025",
					Kind:        "rsu",
					Symbol:      "SYNTH-US",
					Owner:       "Alex",
					GrantDate:   "2025-01-15",
					TotalShares: shares,
					VestingSchedule: []planning.EquityVestTranche{
						{ID: "t1", VestDate: "2026-01-15", Shares: shares},
					},
				},
			}); err != nil {
				t.Fatal(err)
			}
			if _, err := h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{
				Property: planning.RealEstateProperty{
					ID:                        "home-1",
					Name:                      "Oak Residence",
					Kind:                      "primary_residence",
					Owner:                     "Alex",
					PurchaseDate:              "2025-02-01",
					PurchasePrice:             planning.USDFromCents(45000000),
					PrimaryResidenceStartDate: "2025-02-01",
					PrimaryResidenceEndDate:   "2030-02-01",
				},
			}); err != nil {
				t.Fatal(err)
			}

			if res.Snap2025, err = h.HouseholdSnapshotAsOf(ctx, planning.AsOfQuery{EffectiveDate: "2025-12-31"}); err != nil {
				t.Fatalf("HouseholdSnapshotAsOf(2025-12-31): %v", err)
			}
			if res.Snap2026, err = h.HouseholdSnapshotAsOf(ctx, planning.AsOfQuery{EffectiveDate: "2026-06-15"}); err != nil {
				t.Fatalf("HouseholdSnapshotAsOf(2026-06-15): %v", err)
			}
			if res.CurrState, err = h.StateSummary(ctx); err != nil {
				t.Fatalf("StateSummary: %v", err)
			}

			// Compare deterministic JSON across memory, sqlite, and postgres.
			gotJSON, err := json.Marshal(res)
			if err != nil {
				t.Fatal(err)
			}
			if baselineJSON == nil {
				baselineJSON = gotJSON
			} else if !bytes.Equal(baselineJSON, gotJSON) {
				t.Fatalf("3-backend AsOf parity mismatch on %s:\nmemory=%s\n%s=%s", backend, baselineJSON, backend, gotJSON)
			}
		})
	}
}
