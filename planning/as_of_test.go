package planning_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/internal/storage"
	"github.com/KameronKales/planfi-cli/planning"
)

func mustParseUTC(t *testing.T, ts string) time.Time {
	t.Helper()
	parsed, err := time.Parse(time.RFC3339Nano, ts)
	if err != nil {
		t.Fatalf("parse timestamp %q: %v", ts, err)
	}
	return parsed.UTC()
}

func sha256File(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func copyFixtureFile(t *testing.T, src, dst string) {
	t.Helper()
	in, err := os.Open(src)
	if err != nil {
		t.Fatalf("open %s: %v", src, err)
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatalf("create %s: %v", dst, err)
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		t.Fatalf("copy %s -> %s: %v", src, dst, err)
	}
	if err := out.Close(); err != nil {
		t.Fatalf("close %s: %v", dst, err)
	}
}

func TestAsOfWorkedBoundaryCasesT1ThroughT5(t *testing.T) {
	ctx := t.Context()
	st := memory.New()
	h, err := planning.WithStore(st)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()

	// --- T-1 (HSA Partial Reimbursement Timeline) & T-2 (Retroactive Correction + Knowledge Cutoff) ---
	hsaRev1 := planning.HSAReceipt{
		ID:           "hsa-dental-1",
		HSAAccountID: "hsa-main",
		ServiceDate:  "2024-05-10",
		Provider:     "Example Dental",
		Description:  "Crown replacement",
		Amount:       planning.USDFromCents(51237), // $512.37
	}
	hsaRev2 := planning.HSAReceipt{
		ID:               "hsa-dental-1",
		HSAAccountID:     "hsa-main",
		ServiceDate:      "2024-05-10",
		Provider:         "Example Dental",
		Description:      "Crown replacement",
		Amount:           planning.USDFromCents(51237), // $512.37
		ReimbursedAmount: planning.USDFromCents(20012), // $200.12
		ReimbursedOn:     "2026-02-01",
	}
	hsaRev3 := planning.HSAReceipt{
		ID:           "hsa-dental-1",
		HSAAccountID: "hsa-main",
		ServiceDate:  "2024-05-10",
		Provider:     "Example Dental",
		Description:  "Corrected dental bill",
		Amount:       planning.USDFromCents(54000), // $540.00
	}

	writeHSARev := func(rev int64, effectiveAt string, recordedAt time.Time, r planning.HSAReceipt) {
		t.Helper()
		payload, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		currentBytes, err := json.Marshal(struct {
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
				CurrentValue:       currentBytes,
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

	writeHSARev(1, "2024-05-10", mustParseUTC(t, "2024-05-12T10:00:00Z"), hsaRev1)
	writeHSARev(2, "2026-02-01", mustParseUTC(t, "2026-02-02T08:00:00Z"), hsaRev2)

	// T-1(a): ("2024-05-09", nil) -> absent (0 receipts, $0.00).
	gotT1a, err := h.HSAReceiptsAsOf(ctx, planning.AsOfQuery{EffectiveDate: "2024-05-09"}, planning.HSAReceiptFilter{})
	if err != nil || len(gotT1a) != 0 {
		t.Fatalf("T-1(a) got (%+v, %v), want 0 receipts", gotT1a, err)
	}
	// T-1(b): ("2025-12-31", nil) -> Rev 1: amount=$512.37, unreimbursed=$512.37.
	gotT1b, err := h.HSAReceiptsAsOf(ctx, planning.AsOfQuery{EffectiveDate: "2025-12-31"}, planning.HSAReceiptFilter{})
	if err != nil || len(gotT1b) != 1 {
		t.Fatalf("T-1(b) got (%+v, %v), want 1 receipt", gotT1b, err)
	}
	if gotT1b[0].Revision != "1" || gotT1b[0].Receipt.Amount.Cents() != 51237 || gotT1b[0].UnreimbursedAmount.Cents() != 51237 {
		t.Fatalf("T-1(b) got %+v, want rev 1 amount=51237 unreimbursed=51237", gotT1b[0])
	}
	// T-1(c): ("2026-02-01", nil) -> Rev 2: amount=$512.37, reimbursed=$200.12, unreimbursed=$312.25.
	gotT1c, err := h.HSAReceiptsAsOf(ctx, planning.AsOfQuery{EffectiveDate: "2026-02-01"}, planning.HSAReceiptFilter{})
	if err != nil || len(gotT1c) != 1 {
		t.Fatalf("T-1(c) got (%+v, %v), want 1 receipt", gotT1c, err)
	}
	if gotT1c[0].Revision != "2" || gotT1c[0].Receipt.Amount.Cents() != 51237 || gotT1c[0].Receipt.ReimbursedAmount.Cents() != 20012 || gotT1c[0].UnreimbursedAmount.Cents() != 31225 {
		t.Fatalf("T-1(c) got %+v, want rev 2 amount=51237 reimbursed=20012 unreimbursed=31225", gotT1c[0])
	}

	// Add T-2 retroactive correction Rev 3 (effectiveAt 2024-05-10, recordedAt 2026-03-15T12:00:00Z, $540.00).
	writeHSARev(3, "2024-05-10", mustParseUTC(t, "2026-03-15T12:00:00Z"), hsaRev3)

	// T-2(a): ("2025-12-31", "2026-01-01T00:00:00Z") -> Rev 1 ($512.37) because Rev 3 excluded by recordedCutoff.
	cutoffT2a := mustParseUTC(t, "2026-01-01T00:00:00Z")
	gotT2a, err := h.HSAReceiptsAsOf(ctx, planning.AsOfQuery{EffectiveDate: "2025-12-31", RecordedCutoff: &cutoffT2a}, planning.HSAReceiptFilter{})
	if err != nil || len(gotT2a) != 1 || gotT2a[0].Revision != "1" || gotT2a[0].UnreimbursedAmount.Cents() != 51237 {
		t.Fatalf("T-2(a) got (%+v, %v), want rev 1 unreimbursed=51237", gotT2a, err)
	}
	// T-2(b): ("2025-12-31", nil) -> Rev 3 ($540.00) because Rev 3 ties on 2024-05-10 and Rev 3 > Rev 1.
	gotT2b, err := h.HSAReceiptsAsOf(ctx, planning.AsOfQuery{EffectiveDate: "2025-12-31"}, planning.HSAReceiptFilter{})
	if err != nil || len(gotT2b) != 1 || gotT2b[0].Revision != "3" || gotT2b[0].Receipt.Amount.Cents() != 54000 || gotT2b[0].UnreimbursedAmount.Cents() != 54000 {
		t.Fatalf("T-2(b) got (%+v, %v), want rev 3 amount=54000 unreimbursed=54000", gotT2b, err)
	}
	// T-2(c): ("2026-03-20", nil) -> Rev 2 ($312.25 unreimbursed) because effectiveAt 2026-02-01 > 2024-05-10 beats Rev 3!
	gotT2c, err := h.HSAReceiptsAsOf(ctx, planning.AsOfQuery{EffectiveDate: "2026-03-20"}, planning.HSAReceiptFilter{})
	if err != nil || len(gotT2c) != 1 || gotT2c[0].Revision != "2" || gotT2c[0].UnreimbursedAmount.Cents() != 31225 {
		t.Fatalf("T-2(c) got (%+v, %v), want rev 2 unreimbursed=31225", gotT2c, err)
	}

	// --- T-3 (Quote Price History Replay) ---
	p1, err := planning.ParseUnitPrice("250.125")
	if err != nil {
		t.Fatal(err)
	}
	p2, err := planning.ParseUnitPrice("294.75")
	if err != nil {
		t.Fatal(err)
	}
	pOlder, err := planning.ParseUnitPrice("260.00")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.SaveQuotes(ctx, []planning.QuoteObservation{{
		Symbol: "SYNTH-US",
		Price:  p1,
		AsOf:   mustParseUTC(t, "2025-12-31T21:00:00Z"),
		Source: "test-feed",
	}}); err != nil {
		t.Fatalf("SaveQuotes rev 1: %v", err)
	}
	if _, err := h.SaveQuotes(ctx, []planning.QuoteObservation{{
		Symbol: "SYNTH-US",
		Price:  p2,
		AsOf:   mustParseUTC(t, "2026-06-15T20:00:00Z"),
		Source: "test-feed",
	}}); err != nil {
		t.Fatalf("SaveQuotes rev 2: %v", err)
	}
	// Attempt older quote 2026-03-01 fails and writes 0 revisions.
	if _, err := h.SaveQuotes(ctx, []planning.QuoteObservation{{
		Symbol: "SYNTH-US",
		Price:  pOlder,
		AsOf:   mustParseUTC(t, "2026-03-01T20:00:00Z"),
		Source: "test-feed",
	}}); !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("older SaveQuotes err = %v, want ErrInvalidInput", err)
	}
	// Verify total quote_observation rows == 2.
	if err := st.View(ctx, func(r household.Reader) error {
		rows, err := r.Scan("v1/quote_obs", household.ScanOptions{Prefix: []string{"SYNTH-US"}})
		if err != nil {
			return err
		}
		if len(rows) != 2 {
			t.Fatalf("quote_obs row count = %d, want 2", len(rows))
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// T-3(a): 2025-12-31 -> $250.125
	qT3a, err := h.QuotesAsOf(ctx, planning.AsOfQuery{EffectiveDate: "2025-12-31"}, []string{"SYNTH-US"})
	if err != nil || len(qT3a) != 1 || qT3a[0].Price.String() != "250.125" {
		t.Fatalf("T-3(a) got (%+v, %v), want 250.125", qT3a, err)
	}
	// T-3(b): 2026-06-14 -> $250.125
	qT3b, err := h.QuotesAsOf(ctx, planning.AsOfQuery{EffectiveDate: "2026-06-14"}, []string{"SYNTH-US"})
	if err != nil || len(qT3b) != 1 || qT3b[0].Price.String() != "250.125" {
		t.Fatalf("T-3(b) got (%+v, %v), want 250.125", qT3b, err)
	}
	// T-3(c): 2026-06-15 -> $294.75
	qT3c, err := h.QuotesAsOf(ctx, planning.AsOfQuery{EffectiveDate: "2026-06-15"}, []string{"SYNTH-US"})
	if err != nil || len(qT3c) != 1 || qT3c[0].Price.String() != "294.75" {
		t.Fatalf("T-3(c) got (%+v, %v), want 294.75", qT3c, err)
	}
	// Before first quote date: empty on full scan, ErrNotFound on filtered symbol.
	qBefore, err := h.QuotesAsOf(ctx, planning.AsOfQuery{EffectiveDate: "2025-12-30"}, nil)
	if err != nil || len(qBefore) != 0 {
		t.Fatalf("before first quote got (%+v, %v), want empty", qBefore, err)
	}
	if _, err := h.QuotesAsOf(ctx, planning.AsOfQuery{EffectiveDate: "2025-12-30"}, []string{"SYNTH-US"}); !errors.Is(err, household.ErrNotFound) {
		t.Fatalf("before first quote symbol lookup err = %v, want ErrNotFound", err)
	}

	// --- T-4 & T-5 via public planning.ReadAsOf / planning.ScanAsOf ---
	type pV1 struct {
		Amount string `json:"amount"`
	}
	type pV2 struct {
		Amount     string `json:"amount"`
		BasisCents int64  `json:"basisCents"`
	}
	if err := st.Update(ctx, func(tx household.Writer) error {
		if err := storage.WriteDual(tx, storage.DualWriteRequest{
			CurrentCollection:  "v1/p_cur",
			RevisionCollection: "v1/p_rev",
			EntityParts:        []string{"e1"},
			CurrentValue:       []byte(`{"amount":"1000.00"}`),
			SchemaVersion:      1,
			Revision:           1,
			EffectiveAt:        "2025-01-01",
			RecordedAt:         mustParseUTC(t, "2025-01-01T00:00:00Z"),
			Payload:            json.RawMessage(`{"amount":"1000.00"}`),
		}); err != nil {
			return err
		}
		if err := storage.TombstoneDual(tx, storage.DualWriteRequest{
			CurrentCollection:  "v1/p_cur",
			RevisionCollection: "v1/p_rev",
			EntityParts:        []string{"e1"},
			SchemaVersion:      1,
			Revision:           2,
			EffectiveAt:        "2026-01-01",
			RecordedAt:         mustParseUTC(t, "2026-01-01T00:00:00Z"),
		}); err != nil {
			return err
		}
		if err := storage.WriteDual(tx, storage.DualWriteRequest{
			CurrentCollection:  "v1/u_cur",
			RevisionCollection: "v1/u_rev",
			EntityParts:        []string{"v1-rec"},
			CurrentValue:       []byte(`{"amount":"123.45"}`),
			SchemaVersion:      1,
			Revision:           1,
			EffectiveAt:        "2025-01-01",
			RecordedAt:         mustParseUTC(t, "2025-01-01T00:00:00Z"),
			Payload:            json.RawMessage(`{"amount":"123.45"}`),
		}); err != nil {
			return err
		}
		return storage.WriteDual(tx, storage.DualWriteRequest{
			CurrentCollection:  "v1/u_cur",
			RevisionCollection: "v1/u_rev",
			EntityParts:        []string{"v3-rec"},
			CurrentValue:       []byte(`{"amount":"500.00"}`),
			SchemaVersion:      3,
			Revision:           1,
			EffectiveAt:        "2025-01-01",
			RecordedAt:         mustParseUTC(t, "2025-01-01T00:00:00Z"),
			Payload:            json.RawMessage(`{"amount":"500.00"}`),
		})
	}); err != nil {
		t.Fatal(err)
	}

	upcasters := map[int]planning.UpcasterFunc{
		1: func(raw json.RawMessage) (json.RawMessage, error) {
			var v1 pV1
			if err := json.Unmarshal(raw, &v1); err != nil {
				return nil, err
			}
			return json.Marshal(pV2{Amount: v1.Amount, BasisCents: 12345})
		},
	}

	if err := st.View(ctx, func(r household.Reader) error {
		// T-4 via planning.ReadAsOf / planning.ScanAsOf.
		e1Before, err := planning.ReadAsOf[pV1](r, "v1/p_rev", []string{"e1"}, planning.AsOfQuery{EffectiveDate: "2025-12-31"}, 1, nil)
		if err != nil || e1Before.Revision != "1" || e1Before.Status != planning.EnvelopeStatusActive || e1Before.Payload.Amount != "1000.00" {
			t.Fatalf("planning T-4(a) got (%+v, %v)", e1Before, err)
		}
		if _, err := planning.ReadAsOf[pV1](r, "v1/p_rev", []string{"e1"}, planning.AsOfQuery{EffectiveDate: "2026-01-01"}, 1, nil); !errors.Is(err, household.ErrNotFound) {
			t.Fatalf("planning T-4(b) err = %v, want ErrNotFound", err)
		}
		e1Tomb, err := planning.ReadAsOf[pV1](r, "v1/p_rev", []string{"e1"}, planning.AsOfQuery{EffectiveDate: "2026-01-01", IncludeTombstoned: true}, 1, nil)
		if err != nil || e1Tomb.Revision != "2" || e1Tomb.Status != planning.EnvelopeStatusTombstoned {
			t.Fatalf("planning T-4(c) got (%+v, %v)", e1Tomb, err)
		}

		// T-5 via planning.ReadAsOf / planning.ScanAsOf.
		u1, err := planning.ReadAsOf[pV2](r, "v1/u_rev", []string{"v1-rec"}, planning.AsOfQuery{EffectiveDate: "2025-06-01"}, 2, upcasters)
		if err != nil || u1.SchemaVersion != 2 || u1.Payload.Amount != "123.45" || u1.Payload.BasisCents != 12345 {
			t.Fatalf("planning T-5 v1->v2 got (%+v, %v)", u1, err)
		}
		u2, err := planning.ReadAsOf[pV2](r, "v1/u_rev", []string{"v1-rec"}, planning.AsOfQuery{EffectiveDate: "2025-06-01"}, 2, upcasters)
		if err != nil || !reflect.DeepEqual(u1, u2) {
			t.Fatalf("planning T-5 second decode mismatch: %+v vs %+v (err=%v)", u1, u2, err)
		}
		if _, err := planning.ReadAsOf[pV2](r, "v1/u_rev", []string{"v3-rec"}, planning.AsOfQuery{EffectiveDate: "2025-06-01"}, 2, upcasters); !errors.Is(err, planning.ErrUnsupportedSchemaVersion) {
			t.Fatalf("planning T-5 v3 ReadAsOf err = %v, want ErrUnsupportedSchemaVersion", err)
		}
		if _, err := planning.ScanAsOf[pV2](r, "v1/u_rev", nil, planning.AsOfQuery{EffectiveDate: "2025-06-01"}, 2, upcasters); !errors.Is(err, planning.ErrUnsupportedSchemaVersion) {
			t.Fatalf("planning T-5 v3 ScanAsOf err = %v, want ErrUnsupportedSchemaVersion", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// Verify domain-typed (*Household).*AsOf methods also fail closed on future schemaVersion
	// without falling back to stale v1 revisions or *_current.
	if err := st.Update(ctx, func(tx household.Writer) error {
		payload, err := json.Marshal(hsaRev2)
		if err != nil {
			return err
		}
		curBytes, err := json.Marshal(struct {
			Revision int64  `json:"revision"`
			Document string `json:"receipt_json"`
		}{Revision: 4, Document: string(payload)})
		if err != nil {
			return err
		}
		return storage.WriteDual(tx, storage.DualWriteRequest{
			CurrentCollection:  "v1/hsareceipt",
			RevisionCollection: "v1/hsareceipt_rev",
			EntityParts:        []string{"hsa-dental-1"},
			CurrentValue:       curBytes,
			SchemaVersion:      2,
			Revision:           4,
			EffectiveAt:        "2026-06-01",
			RecordedAt:         mustParseUTC(t, "2026-06-01T00:00:00Z"),
			Payload:            payload,
		})
	}); err != nil {
		t.Fatalf("write future v2 HSA revision: %v", err)
	}
	if _, err := h.HSAReceiptsAsOf(ctx, planning.AsOfQuery{EffectiveDate: "2025-12-31"}, planning.HSAReceiptFilter{}); !errors.Is(err, planning.ErrUnsupportedSchemaVersion) {
		t.Fatalf("HSAReceiptsAsOf with v2 revision err = %v, want ErrUnsupportedSchemaVersion", err)
	}
	if _, err := h.HouseholdSnapshotAsOf(ctx, planning.AsOfQuery{EffectiveDate: "2025-12-31"}); !errors.Is(err, planning.ErrUnsupportedSchemaVersion) {
		t.Fatalf("HouseholdSnapshotAsOf with v2 revision err = %v, want ErrUnsupportedSchemaVersion", err)
	}
}

func TestAsOfAllHouseholdDomainsAndSnapshot(t *testing.T) {
	ctx := t.Context()
	st := memory.New()
	h, err := planning.WithStore(st)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()

	// 1. Reporting currency transitions: default USD before 2025-06-01 -> EUR -> GBP.
	writeCurrencyRev := func(rev int64, effectiveAt string, recordedAt time.Time, code string) {
		t.Helper()
		docBytes, _ := json.Marshal(planning.ReportingCurrency{Currency: code})
		curBytes, _ := json.Marshal(struct {
			Document string `json:"document"`
		}{Document: string(docBytes)})
		if err := st.Update(ctx, func(tx household.Writer) error {
			return storage.WriteDual(tx, storage.DualWriteRequest{
				CurrentCollection:  "v1/currency",
				RevisionCollection: "v1/currency_rev",
				EntityParts:        []string{"settings", "reporting"},
				CurrentValue:       curBytes,
				SchemaVersion:      1,
				Revision:           rev,
				EffectiveAt:        effectiveAt,
				RecordedAt:         recordedAt,
				Payload:            docBytes,
			})
		}); err != nil {
			t.Fatal(err)
		}
	}
	writeCurrencyRev(1, "2025-06-01", mustParseUTC(t, "2025-06-01T00:00:00Z"), "EUR")
	writeCurrencyRev(2, "2026-01-01", mustParseUTC(t, "2026-01-01T00:00:00Z"), "GBP")

	for _, tc := range []struct {
		date string
		want string
	}{
		{"2025-05-31", "USD"},
		{"2025-06-01", "EUR"},
		{"2025-12-31", "EUR"},
		{"2026-01-01", "GBP"},
	} {
		got, err := h.ReportingCurrencyAsOf(ctx, planning.AsOfQuery{EffectiveDate: tc.date})
		if err != nil || got != tc.want {
			t.Fatalf("ReportingCurrencyAsOf(%s) = (%q, %v), want %q", tc.date, got, err, tc.want)
		}
	}

	// 2. Scenarios: create, edit, and verify ScenarioAsOf across revisions.
	sampleRaw, err := os.ReadFile(filepath.Join("..", "examples", "plan.json"))
	if err != nil {
		t.Fatalf("read examples/plan.json: %v", err)
	}
	sInfo, err := h.CreateScenarioDocument(ctx, "base", sampleRaw)
	if err != nil {
		t.Fatalf("CreateScenarioDocument: %v", err)
	}
	// Backdate Rev 1 effectiveAt to 2025-01-01 and append Rev 2 at 2026-01-01 (archived) to test timeline deterministically.
	origScenario, err := h.GetScenario(ctx, "base")
	if err != nil {
		t.Fatal(err)
	}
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
		envBytes, err := storage.EncodeEnvelope(env)
		if err != nil {
			return err
		}
		rec.Envelope = string(envBytes)
		rowBytes, err := json.Marshal(rec)
		if err != nil {
			return err
		}
		if err := tx.Put(household.Key{Collection: "v1/scenario_rev", Parts: rows[0].Parts}, rowBytes); err != nil {
			return err
		}
		archivedAt := "2026-01-01T12:00:00Z"
		env2Payload := env.Payload
		env2Payload.ArchivedAt = &archivedAt
		payload2Bytes, err := json.Marshal(env2Payload)
		if err != nil {
			return err
		}
		cur2Bytes, err := json.Marshal(storage.ScenarioHeader{
			Name:       env2Payload.Name,
			Revision:   2,
			CashSource: env2Payload.CashSource,
			ArchivedAt: env2Payload.ArchivedAt,
		})
		if err != nil {
			return err
		}
		return storage.WriteDual(tx, storage.DualWriteRequest{
			CurrentCollection:  "v1/scenario",
			RevisionCollection: "v1/scenario_rev",
			EntityParts:        []string{"base"},
			CurrentValue:       cur2Bytes,
			SchemaVersion:      1,
			Revision:           2,
			EffectiveAt:        "2026-01-01",
			RecordedAt:         mustParseUTC(t, "2026-01-01T12:00:00Z"),
			Payload:            payload2Bytes,
		})
	}); err != nil {
		t.Fatalf("setup scenario timeline: %v", err)
	}
	_ = sInfo

	if _, err := h.ScenarioAsOf(ctx, "base", planning.AsOfQuery{EffectiveDate: "2024-12-31"}); !errors.Is(err, household.ErrNotFound) {
		t.Fatalf("ScenarioAsOf before creation err = %v, want ErrNotFound", err)
	}
	sc2025, err := h.ScenarioAsOf(ctx, "base", planning.AsOfQuery{EffectiveDate: "2025-06-01"})
	if err != nil || sc2025.Revision != "1" || sc2025.Archived || !reflect.DeepEqual(sc2025.Plan, origScenario.Plan) {
		t.Fatalf("ScenarioAsOf(2025-06-01) got (rev=%s archived=%v, err=%v)", sc2025.Revision, sc2025.Archived, err)
	}
	sc2026, err := h.ScenarioAsOf(ctx, "base", planning.AsOfQuery{EffectiveDate: "2026-01-01"})
	if err != nil || sc2026.Revision != "2" || !sc2026.Archived {
		t.Fatalf("ScenarioAsOf(2026-01-01) got (rev=%s archived=%v, err=%v)", sc2026.Revision, sc2026.Archived, err)
	}

	// 3. Equity grant + real estate property via public Save* APIs.
	shares, err := planning.ParseShareQuantity("250.5")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.SaveEquityGrant(ctx, planning.SaveEquityGrantRequest{
		Grant: planning.EquityGrant{
			ID:          "rsu-1",
			Kind:        "rsu",
			Symbol:      "SYNTH",
			Owner:       "Alex",
			GrantDate:   "2025-03-01",
			TotalShares: shares,
			VestingSchedule: []planning.EquityVestTranche{
				{ID: "t1", VestDate: "2026-03-01", Shares: shares},
			},
		},
	}); err != nil {
		t.Fatalf("SaveEquityGrant: %v", err)
	}
	if _, err := h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{
		Property: planning.RealEstateProperty{
			ID:                        "home-1",
			Name:                      "Maple House",
			Kind:                      "primary_residence",
			Owner:                     "Alex",
			PurchaseDate:              "2025-04-15",
			PurchasePrice:             planning.USDFromCents(42500050),
			ClosingCosts:              planning.USDFromCents(850025),
			CapitalImprovements:       planning.USDFromCents(1500000),
			PrimaryResidenceStartDate: "2025-04-15",
			PrimaryResidenceEndDate:   "2030-04-15",
		},
	}); err != nil {
		t.Fatalf("SaveRealEstateProperty: %v", err)
	}

	// 4. Investment account with v1/valuation history including a backdated statement correction!
	acctRev1, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID:          "brok-1",
			Name:        "Taxable Brokerage",
			Owners:      []string{"Alex"},
			Institution: "Example Broker",
			Kind:        "brokerage",
			AsOf:        "2025-12-31",
			Balance:     planning.KnownBalance(planning.USDFromCents(1000000)), // $10,000.00
		},
	})
	if err != nil {
		t.Fatalf("SaveInvestmentAccount rev 1: %v", err)
	}
	acctRev2, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Revision: acctRev1.Revision,
		Account: planning.InvestmentAccount{
			ID:          "brok-1",
			Name:        "Taxable Brokerage",
			Owners:      []string{"Alex"},
			Institution: "Example Broker",
			Kind:        "brokerage",
			AsOf:        "2026-06-30",
			Balance:     planning.KnownBalance(planning.USDFromCents(1500000)), // $15,000.00
		},
	})
	if err != nil {
		t.Fatalf("SaveInvestmentAccount rev 2: %v", err)
	}
	// Backdated correction for 2025-12-31 ($10,500.00) at Rev 3 must NOT clobber 2026-06-30 Rev 2!
	if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Revision: acctRev2.Revision,
		Account: planning.InvestmentAccount{
			ID:          "brok-1",
			Name:        "Taxable Brokerage",
			Owners:      []string{"Alex"},
			Institution: "Example Broker",
			Kind:        "brokerage",
			AsOf:        "2025-12-31",
			Balance:     planning.KnownBalance(planning.USDFromCents(1050000)), // $10,500.00
		},
	}); err != nil {
		t.Fatalf("SaveInvestmentAccount rev 3 (backdated): %v", err)
	}

	// Verify EquityGrantsAsOf and RealEstatePropertiesAsOf date boundaries and filters.
	if gs, err := h.EquityGrantsAsOf(ctx, planning.AsOfQuery{EffectiveDate: "2025-02-28"}, planning.EquityGrantFilter{}); err != nil || len(gs) != 0 {
		t.Fatalf("EquityGrantsAsOf before grantDate = (%+v, %v), want empty", gs, err)
	}
	if gs, err := h.EquityGrantsAsOf(ctx, planning.AsOfQuery{EffectiveDate: "2025-03-01"}, planning.EquityGrantFilter{Owner: "alex", Kind: "rsu", Symbol: "synth"}); err != nil || len(gs) != 1 || gs[0].Grant.ID != "rsu-1" {
		t.Fatalf("EquityGrantsAsOf on grantDate = (%+v, %v), want rsu-1", gs, err)
	}
	if ps, err := h.RealEstatePropertiesAsOf(ctx, planning.AsOfQuery{EffectiveDate: "2025-04-14"}, planning.RealEstatePropertyFilter{}); err != nil || len(ps) != 0 {
		t.Fatalf("RealEstatePropertiesAsOf before purchaseDate = (%+v, %v), want empty", ps, err)
	}
	if ps, err := h.RealEstatePropertiesAsOf(ctx, planning.AsOfQuery{EffectiveDate: "2025-04-15"}, planning.RealEstatePropertyFilter{Kind: "primary_residence"}); err != nil || len(ps) != 1 || ps[0].Property.PurchasePrice.Cents() != 42500050 {
		t.Fatalf("RealEstatePropertiesAsOf on purchaseDate = (%+v, %v)", ps, err)
	}

	// Verify HouseholdSnapshotAsOf across dates:
	// At 2025-12-31: EUR, base rev 1 (active), rsu-1, home-1, brok-1 rev 3 ($10,500.00 backdated correction).
	snap2025, err := h.HouseholdSnapshotAsOf(ctx, planning.AsOfQuery{EffectiveDate: "2025-12-31"})
	if err != nil {
		t.Fatalf("HouseholdSnapshotAsOf(2025-12-31): %v", err)
	}
	if snap2025.ReportingCurrency != "EUR" {
		t.Fatalf("snap2025.ReportingCurrency = %q, want EUR", snap2025.ReportingCurrency)
	}
	if len(snap2025.Scenarios) != 1 || snap2025.Scenarios[0].Revision != "1" || snap2025.Scenarios[0].Archived {
		t.Fatalf("snap2025.Scenarios = %+v, want base rev 1 active", snap2025.Scenarios)
	}
	if len(snap2025.EquityGrants) != 1 || len(snap2025.RealEstateProperties) != 1 {
		t.Fatalf("snap2025 grants=%d props=%d, want 1 each", len(snap2025.EquityGrants), len(snap2025.RealEstateProperties))
	}
	if len(snap2025.InvestmentAccounts) != 1 || snap2025.InvestmentAccounts[0].Revision != "3" {
		t.Fatalf("snap2025.InvestmentAccounts = %+v, want brok-1 rev 3", snap2025.InvestmentAccounts)
	}
	if bal, ok := snap2025.InvestmentAccounts[0].Account.Balance.Value(); !ok || bal.Cents() != 1050000 {
		t.Fatalf("snap2025 brok-1 balance = (%v, %v), want $10,500.00", bal, ok)
	}

	// At 2026-07-01: GBP, base rev 2 (archived), brok-1 rev 2 ($15,000.00 — NOT clobbered by rev 3!).
	snap2026, err := h.HouseholdSnapshotAsOf(ctx, planning.AsOfQuery{EffectiveDate: "2026-07-01"})
	if err != nil {
		t.Fatalf("HouseholdSnapshotAsOf(2026-07-01): %v", err)
	}
	if snap2026.ReportingCurrency != "GBP" {
		t.Fatalf("snap2026.ReportingCurrency = %q, want GBP", snap2026.ReportingCurrency)
	}
	if len(snap2026.Scenarios) != 1 || snap2026.Scenarios[0].Revision != "2" || !snap2026.Scenarios[0].Archived {
		t.Fatalf("snap2026.Scenarios = %+v, want base rev 2 archived", snap2026.Scenarios)
	}
	if len(snap2026.InvestmentAccounts) != 1 || snap2026.InvestmentAccounts[0].Revision != "2" {
		t.Fatalf("snap2026.InvestmentAccounts = %+v, want brok-1 rev 2", snap2026.InvestmentAccounts)
	}
	if bal, ok := snap2026.InvestmentAccounts[0].Account.Balance.Value(); !ok || bal.Cents() != 1500000 {
		t.Fatalf("snap2026 brok-1 balance = (%v, %v), want $15,000.00", bal, ok)
	}
}

func TestAsOfInvalidInputs(t *testing.T) {
	ctx := t.Context()
	st := memory.New()
	h, err := planning.WithStore(st)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()

	zeroTime := time.Time{}
	badQueries := []planning.AsOfQuery{
		{EffectiveDate: ""},
		{EffectiveDate: "2026-02-30"},
		{EffectiveDate: "2026-6-1"},
		{EffectiveDate: "2026-01-01", RecordedCutoff: &zeroTime},
	}
	for _, q := range badQueries {
		if _, err := h.QuotesAsOf(ctx, q, nil); !errors.Is(err, planning.ErrInvalidInput) {
			t.Fatalf("QuotesAsOf(%+v) err = %v, want ErrInvalidInput", q, err)
		}
		if _, err := h.ScenarioAsOf(ctx, "base", q); !errors.Is(err, planning.ErrInvalidInput) {
			t.Fatalf("ScenarioAsOf(%+v) err = %v, want ErrInvalidInput", q, err)
		}
		if _, err := h.EquityGrantsAsOf(ctx, q, planning.EquityGrantFilter{}); !errors.Is(err, planning.ErrInvalidInput) {
			t.Fatalf("EquityGrantsAsOf(%+v) err = %v, want ErrInvalidInput", q, err)
		}
		if _, err := h.RealEstatePropertiesAsOf(ctx, q, planning.RealEstatePropertyFilter{}); !errors.Is(err, planning.ErrInvalidInput) {
			t.Fatalf("RealEstatePropertiesAsOf(%+v) err = %v, want ErrInvalidInput", q, err)
		}
		if _, err := h.HSAReceiptsAsOf(ctx, q, planning.HSAReceiptFilter{}); !errors.Is(err, planning.ErrInvalidInput) {
			t.Fatalf("HSAReceiptsAsOf(%+v) err = %v, want ErrInvalidInput", q, err)
		}
		if _, err := h.ReportingCurrencyAsOf(ctx, q); !errors.Is(err, planning.ErrInvalidInput) {
			t.Fatalf("ReportingCurrencyAsOf(%+v) err = %v, want ErrInvalidInput", q, err)
		}
		if _, err := h.HouseholdSnapshotAsOf(ctx, q); !errors.Is(err, planning.ErrInvalidInput) {
			t.Fatalf("HouseholdSnapshotAsOf(%+v) err = %v, want ErrInvalidInput", q, err)
		}
	}

	// Strict JSON contract checks on AsOfQuery.
	for _, badJSON := range []string{
		`{}`,
		`{"effectiveDate":"2026-01-01","unknown":true}`,
		`{"effectiveDate":"2026-01-01","recordedCutoff":null}`,
	} {
		var q planning.AsOfQuery
		if err := json.Unmarshal([]byte(badJSON), &q); !errors.Is(err, planning.ErrInvalidInput) {
			t.Fatalf("Unmarshal(%s) err = %v, want ErrInvalidInput", badJSON, err)
		}
	}

	validQ := planning.AsOfQuery{EffectiveDate: "2026-01-01"}
	if _, err := h.ScenarioAsOf(ctx, "", validQ); !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("ScenarioAsOf empty id err = %v, want ErrInvalidInput", err)
	}
	if _, err := h.QuotesAsOf(ctx, validQ, []string{"BAD SYMBOL"}); !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("QuotesAsOf invalid symbol err = %v, want ErrInvalidInput", err)
	}
	if _, err := h.EquityGrantsAsOf(ctx, validQ, planning.EquityGrantFilter{Kind: "bogus"}); !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("EquityGrantsAsOf invalid kind err = %v, want ErrInvalidInput", err)
	}
	if _, err := h.RealEstatePropertiesAsOf(ctx, validQ, planning.RealEstatePropertyFilter{Kind: "bogus"}); !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("RealEstatePropertiesAsOf invalid kind err = %v, want ErrInvalidInput", err)
	}
	if _, err := h.HSAReceiptsAsOf(ctx, validQ, planning.HSAReceiptFilter{HSAAccountID: " bad "}); !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("HSAReceiptsAsOf invalid hsaAccountId err = %v, want ErrInvalidInput", err)
	}
}

func TestAsOfPreV13ReadOnlyFallbackNoMutation(t *testing.T) {
	ctx := t.Context()

	// Part A: Un-backfilled legacy Memory store (works under -tags planfi_nosqlite).
	t.Run("memory_unseeded_fallback", func(t *testing.T) {
		st := memory.New()
		asOf := "2025-10-01T20:00:00Z"
		quoteBytes, _ := json.Marshal(storage.Quote{Price: 123.45, AsOf: &asOf, Source: "legacy-feed"})
		grantDoc, _ := json.Marshal(planning.EquityGrant{
			ID:          "legacy-rsu",
			Kind:        "rsu",
			Symbol:      "SYNTH",
			Owner:       "Alex",
			GrantDate:   "2024-06-01",
			TotalShares: mustAsOfShareQty(t, "50"),
			VestingSchedule: []planning.EquityVestTranche{
				{ID: "t1", VestDate: "2025-06-01", Shares: mustAsOfShareQty(t, "50")},
			},
		})
		grantRow, _ := json.Marshal(struct {
			Revision int64  `json:"revision"`
			Document string `json:"grant_json"`
		}{Revision: 3, Document: string(grantDoc)})
		curDoc, _ := json.Marshal(planning.ReportingCurrency{Currency: "CAD"})
		curRow, _ := json.Marshal(struct {
			Document string `json:"document"`
		}{Document: string(curDoc)})

		if err := st.Update(ctx, func(tx household.Writer) error {
			if err := tx.Put(storage.K("quote", "SYNTH-US"), quoteBytes); err != nil {
				return err
			}
			if err := tx.Put(storage.K("equitygrant", "legacy-rsu"), grantRow); err != nil {
				return err
			}
			return tx.Put(storage.K("currency", "settings", "reporting"), curRow)
		}); err != nil {
			t.Fatal(err)
		}

		// Wrap read-only so any accidental write fails with ErrWriteNotPermitted.
		hRO, err := planning.WithReadOnlyStore(st)
		if err != nil {
			t.Fatal(err)
		}
		defer hRO.Close()

		// Before synthesized effective dates -> absent / default USD.
		if qs, err := hRO.QuotesAsOf(ctx, planning.AsOfQuery{EffectiveDate: "2025-09-30"}, nil); err != nil || len(qs) != 0 {
			t.Fatalf("pre-v13 QuotesAsOf before asOf = (%+v, %v), want empty", qs, err)
		}
		if gs, err := hRO.EquityGrantsAsOf(ctx, planning.AsOfQuery{EffectiveDate: "2024-05-31"}, planning.EquityGrantFilter{}); err != nil || len(gs) != 0 {
			t.Fatalf("pre-v13 EquityGrantsAsOf before grantDate = (%+v, %v), want empty", gs, err)
		}

		// On/after synthesized effective dates -> records reconstructed with revision preserved.
		snap, err := hRO.HouseholdSnapshotAsOf(ctx, planning.AsOfQuery{EffectiveDate: "2025-10-01"})
		if err != nil {
			t.Fatalf("pre-v13 HouseholdSnapshotAsOf: %v", err)
		}
		if snap.ReportingCurrency != "CAD" {
			t.Fatalf("snap.ReportingCurrency = %q, want CAD", snap.ReportingCurrency)
		}
		if len(snap.Quotes) != 1 || snap.Quotes[0].Price.String() != "123.45" {
			t.Fatalf("snap.Quotes = %+v, want SYNTH-US 123.45", snap.Quotes)
		}
		if len(snap.EquityGrants) != 1 || snap.EquityGrants[0].Revision != "3" {
			t.Fatalf("snap.EquityGrants = %+v, want legacy-rsu rev 3", snap.EquityGrants)
		}

		// Cutoff strictly before 1970-01-01T00:00:00Z excludes synthesized seed revisions.
		beforeEpoch := mustParseUTC(t, "1969-12-31T23:59:59Z")
		snapBeforeEpoch, err := hRO.HouseholdSnapshotAsOf(ctx, planning.AsOfQuery{EffectiveDate: "2025-10-01", RecordedCutoff: &beforeEpoch})
		if err != nil {
			t.Fatalf("pre-epoch HouseholdSnapshotAsOf: %v", err)
		}
		if snapBeforeEpoch.ReportingCurrency != "USD" || len(snapBeforeEpoch.Quotes) != 0 || len(snapBeforeEpoch.EquityGrants) != 0 {
			t.Fatalf("pre-epoch snapshot should exclude 1970 seed rows: %+v", snapBeforeEpoch)
		}
	})

	// Part B: Frozen pre-v13 SQLite databases opened via OpenReadOnly (v12, v6, and legacy-pre-v1).
	for _, tc := range []struct {
		name       string
		fixture    string
		wantScen   int
		wantQ      int
		wantGrants int
		wantProps  int
		wantHSA    int
		wantInv    int
		wantCur    string
	}{
		{
			name:       "sqlite_v12_readonly",
			fixture:    filepath.Join("..", "testdata", "upgrade-corpus", "v0.1.0-schema12", "household.sqlite"),
			wantScen:   3,
			wantQ:      1,
			wantGrants: 1,
			wantProps:  1,
			wantHSA:    1,
			wantInv:    2,
			wantCur:    "USD",
		},
		{
			name:       "sqlite_v6_readonly",
			fixture:    filepath.Join("..", "testdata", "upgrade-corpus", "v6-pre-inventory", "household.sqlite"),
			wantScen:   2,
			wantQ:      1,
			wantGrants: 0,
			wantProps:  0,
			wantHSA:    0,
			wantInv:    0,
			wantCur:    "USD",
		},
		{
			name:       "sqlite_legacy_pre_v1_readonly",
			fixture:    filepath.Join("..", "testdata", "upgrade-corpus", "legacy-pre-v1", "budget.sqlite"),
			wantScen:   0,
			wantQ:      0,
			wantGrants: 0,
			wantProps:  0,
			wantHSA:    0,
			wantInv:    0,
			wantCur:    "USD",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tmpDir := t.TempDir()
			dbCopy := filepath.Join(tmpDir, "household.sqlite")
			copyFixtureFile(t, tc.fixture, dbCopy)
			beforeHash := sha256File(t, dbCopy)

			hRO, err := planning.OpenReadOnly(ctx, dbCopy)
			if err != nil && strings.Contains(err.Error(), "SQLite") {
				t.Skip(err)
			}
			if err != nil {
				t.Fatalf("OpenReadOnly(%s): %v", tc.name, err)
			}

			snap, err := hRO.HouseholdSnapshotAsOf(ctx, planning.AsOfQuery{EffectiveDate: "2030-12-31"})
			if err != nil {
				hRO.Close()
				t.Fatalf("HouseholdSnapshotAsOf(%s): %v", tc.name, err)
			}
			if len(snap.Scenarios) != tc.wantScen {
				t.Fatalf("%s scenarios = %d, want %d", tc.name, len(snap.Scenarios), tc.wantScen)
			}
			if len(snap.Quotes) != tc.wantQ {
				t.Fatalf("%s quotes = %d, want %d", tc.name, len(snap.Quotes), tc.wantQ)
			}
			if len(snap.EquityGrants) != tc.wantGrants {
				t.Fatalf("%s equityGrants = %d, want %d", tc.name, len(snap.EquityGrants), tc.wantGrants)
			}
			if len(snap.RealEstateProperties) != tc.wantProps {
				t.Fatalf("%s realEstateProperties = %d, want %d", tc.name, len(snap.RealEstateProperties), tc.wantProps)
			}
			if len(snap.HSAReceipts) != tc.wantHSA {
				t.Fatalf("%s hsaReceipts = %d, want %d", tc.name, len(snap.HSAReceipts), tc.wantHSA)
			}
			if len(snap.InvestmentAccounts) != tc.wantInv {
				t.Fatalf("%s investmentAccounts = %d, want %d", tc.name, len(snap.InvestmentAccounts), tc.wantInv)
			}
			if snap.ReportingCurrency != tc.wantCur {
				t.Fatalf("%s reportingCurrency = %q, want %q", tc.name, snap.ReportingCurrency, tc.wantCur)
			}
			if len(snap.Scenarios) > 0 {
				sc, err := hRO.ScenarioAsOf(ctx, snap.Scenarios[0].Scenario, planning.AsOfQuery{EffectiveDate: "2030-12-31"})
				if err != nil {
					hRO.Close()
					t.Fatalf("ScenarioAsOf(%s): %v", tc.name, err)
				}
				if !reflect.DeepEqual(sc, snap.Scenarios[0]) {
					t.Fatalf("ScenarioAsOf mismatch vs snapshot")
				}
			}

			// Confirm writes are still rejected on read-only handle.
			if _, err := hRO.SetReportingCurrency(ctx, planning.ReportingCurrency{Currency: "EUR"}); !errors.Is(err, planning.ErrWriteNotPermitted) {
				hRO.Close()
				t.Fatalf("read-only write err = %v, want ErrWriteNotPermitted", err)
			}
			if err := hRO.Close(); err != nil {
				t.Fatalf("Close: %v", err)
			}

			// Verify byte-for-byte file immutability and no WAL/SHM sidecars.
			afterHash := sha256File(t, dbCopy)
			if beforeHash != afterHash {
				t.Fatalf("%s mutated on OpenReadOnly AsOf read: before=%s after=%s", tc.name, beforeHash, afterHash)
			}
			for _, suffix := range []string{"-wal", "-shm"} {
				if _, err := os.Stat(dbCopy + suffix); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("unexpected sidecar %s created during OpenReadOnly read", dbCopy+suffix)
				}
			}
		})
	}
}

func TestBiTemporalDeterministicJSONEncoding(t *testing.T) {
	ctx := t.Context()
	st := memory.New()
	h, err := planning.WithStore(st)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()

	cutoff := mustParseUTC(t, "2026-06-01T00:00:00Z")
	snap1, err := h.HouseholdSnapshotAsOf(ctx, planning.AsOfQuery{EffectiveDate: "2026-06-01", RecordedCutoff: &cutoff})
	if err != nil {
		t.Fatal(err)
	}
	snap2, err := h.HouseholdSnapshotAsOf(ctx, planning.AsOfQuery{EffectiveDate: "2026-06-01", RecordedCutoff: &cutoff})
	if err != nil {
		t.Fatal(err)
	}
	b1, err := json.Marshal(snap1)
	if err != nil {
		t.Fatal(err)
	}
	b2, err := json.Marshal(snap2)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(b1, b2) {
		t.Fatalf("non-deterministic HouseholdAsOfSnapshot JSON:\n1=%s\n2=%s", b1, b2)
	}
}

func mustAsOfShareQty(t *testing.T, s string) planning.ShareQuantity {
	t.Helper()
	q, err := planning.ParseShareQuantity(s)
	if err != nil {
		t.Fatalf("ParseShareQuantity(%q): %v", s, err)
	}
	return q
}
