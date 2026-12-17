package storage

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/KameronKales/planfi-cli/household"
)

func decodeScenarioRevRows(t *testing.T, r Reader, id string) []VersionedEnvelope[ScenarioRevisionPayload] {
	t.Helper()
	rows, err := Scan(r, "scenario_rev", id)
	if err != nil {
		t.Fatalf("Scan(scenario_rev, %q): %v", id, err)
	}
	out := make([]VersionedEnvelope[ScenarioRevisionPayload], 0, len(rows))
	for _, row := range rows {
		if len(row.Parts) != 2 {
			t.Fatalf("unexpected scenario_rev key parts %v", row.Parts)
		}
		var rec RevisionRecord
		if err := json.Unmarshal(row.Value, &rec); err != nil {
			t.Fatalf("unmarshal RevisionRecord %v: %v", row.Parts, err)
		}
		keyRev, err := ParseRevisionKey(row.Parts[1])
		if err != nil {
			t.Fatalf("ParseRevisionKey(%q): %v", row.Parts[1], err)
		}
		if keyRev != rec.Revision {
			t.Fatalf("revision key %d != record revision %d", keyRev, rec.Revision)
		}
		env, err := DecodeVersioned[ScenarioRevisionPayload]([]byte(rec.Envelope), 1, nil)
		if err != nil {
			t.Fatalf("DecodeVersioned(%v): %v", row.Parts, err)
		}
		out = append(out, env)
	}
	return out
}

func TestScenarioDualWriteLineageAndLazySeed(t *testing.T) {
	ctx := context.Background()
	backends := []string{"memory"}
	if sqliteEnabled {
		backends = append(backends, "sqlite")
	}

	for _, backend := range backends {
		t.Run(backend, func(t *testing.T) {
			var store household.Store
			var target string
			var err error
			if backend == "memory" {
				target, store = registerMemoryStore(t)
			} else {
				target = filepath.Join(t.TempDir(), "scenario-dual.sqlite")
				store, err = OpenStore(ctx, target)
				if err != nil {
					t.Fatalf("OpenStore: %v", err)
				}
				defer store.Close()
			}

			today := time.Now().UTC().Format("2006-01-02")

			// 1. Create rev 1 (with whitespace in input JSON to confirm compact canonical payload).
			input1 := json.RawMessage(`{"years": 30, "age": 40, "stocks": {"initialValue": 25000}, "cash": {"initialValue": 5000}}`)
			if err := store.Update(ctx, func(w Writer) error {
				return Write(w, Scenario{ID: "base", Input: input1}, "Base Plan")
			}); err != nil {
				t.Fatalf("create scenario: %v", err)
			}

			// Duplicate create must fail with ErrScenarioExists and append 0 revisions.
			if err := store.Update(ctx, func(w Writer) error {
				return Write(w, Scenario{ID: "base", Input: input1}, "Dup")
			}); !errors.Is(err, ErrScenarioExists) {
				t.Fatalf("duplicate create err = %v, want ErrScenarioExists", err)
			}

			// 2. Edit rev 1 -> rev 2 (update stocks, drop age, add taxRate).
			input2 := json.RawMessage(`{"years":25,"taxRate":0.22,"stocks":{"initialValue":32000},"cash":{"initialValue":7500}}`)
			if err := store.Update(ctx, func(w Writer) error {
				return Write(w, Scenario{ID: "base", Revision: 1, Input: input2}, "Ignored Name On Edit")
			}); err != nil {
				t.Fatalf("edit scenario: %v", err)
			}

			// Stale revision edit must fail with ErrRevisionConflict and append 0 revisions.
			if err := store.Update(ctx, func(w Writer) error {
				return Write(w, Scenario{ID: "base", Revision: 1, Input: input2}, "")
			}); !errors.Is(err, ErrRevisionConflict) {
				t.Fatalf("stale edit err = %v, want ErrRevisionConflict", err)
			}

			// 3. Link budget cash rev 2 -> rev 3.
			if err := store.Update(ctx, func(w Writer) error {
				return Link(w, "base", "current")
			}); err != nil {
				t.Fatalf("link scenario: %v", err)
			}

			// 4. Unlink budget cash rev 3 -> rev 4.
			if err := store.Update(ctx, func(w Writer) error {
				return Link(w, "base", "")
			}); err != nil {
				t.Fatalf("unlink scenario: %v", err)
			}

			// 5. Idempotent unlink (already unlinked) must append 0 revisions.
			if err := store.Update(ctx, func(w Writer) error {
				return Link(w, "base", "")
			}); err != nil {
				t.Fatalf("idempotent unlink scenario: %v", err)
			}

			// Verify 4 sequential envelopes in v1/scenario_rev and 0 VerifyReader issues.
			if err := store.View(ctx, func(r Reader) error {
				envs := decodeScenarioRevRows(t, r, "base")
				if len(envs) != 4 {
					t.Fatalf("got %d scenario_rev rows, want 4", len(envs))
				}
				wantRevs := []string{"1", "2", "3", "4"}
				for i, env := range envs {
					if env.SchemaVersion != 1 || env.Revision != wantRevs[i] || env.Status != EnvelopeStatusActive {
						t.Fatalf("rev %d header = %+v", i+1, env)
					}
					if env.EffectiveAt != today {
						t.Fatalf("rev %d effectiveAt = %q, want %q", i+1, env.EffectiveAt, today)
					}
					if env.Payload.Name != "Base Plan" {
						t.Fatalf("rev %d name = %q, want Base Plan", i+1, env.Payload.Name)
					}
					if env.Payload.ArchivedAt != nil {
						t.Fatalf("rev %d archived_at = %v, want nil", i+1, *env.Payload.ArchivedAt)
					}
				}
				// Rev 1 input has age=40, years=30.
				var m1 map[string]any
				if err := json.Unmarshal(envs[0].Payload.Input, &m1); err != nil {
					t.Fatalf("unmarshal rev 1 input: %v", err)
				}
				if m1["years"] != float64(30) || m1["age"] != float64(40) {
					t.Fatalf("rev 1 input = %s", envs[0].Payload.Input)
				}
				// Rev 2 input removed age and set years=25, taxRate=0.22.
				var m2 map[string]any
				if err := json.Unmarshal(envs[1].Payload.Input, &m2); err != nil {
					t.Fatalf("unmarshal rev 2 input: %v", err)
				}
				if _, hasAge := m2["age"]; hasAge || m2["years"] != float64(25) || m2["taxRate"] != 0.22 {
					t.Fatalf("rev 2 input = %s", envs[1].Payload.Input)
				}
				// Rev 3 linked cash source "current", preserving rev 2 input.
				if envs[2].Payload.CashSource == nil || *envs[2].Payload.CashSource != "current" {
					t.Fatalf("rev 3 cash source = %v, want current", envs[2].Payload.CashSource)
				}
				if !bytes.Equal(envs[2].Payload.Input, envs[1].Payload.Input) {
					t.Fatalf("rev 3 input mismatch:\ngot:  %s\nwant: %s", envs[2].Payload.Input, envs[1].Payload.Input)
				}
				// Rev 4 unlinked cash source.
				if envs[3].Payload.CashSource != nil {
					t.Fatalf("rev 4 cash source = %v, want nil", *envs[3].Payload.CashSource)
				}

				records, issues, err := VerifyReader(r, Version)
				if err != nil {
					return err
				}
				if len(issues) != 0 {
					t.Fatalf("VerifyReader issues = %+v, want 0", issues)
				}
				if records["scenario"] != 1 || records["scenario_revision"] != 4 {
					t.Fatalf("VerifyReader records = %+v", records)
				}
				return nil
			}); err != nil {
				t.Fatalf("view check: %v", err)
			}

			// 6. Lazy pre-v13 seed on Write: seed raw legacy scenario at rev 3 with 0 rows in v1/scenario_rev.
			legacyCash := "opening"
			if err := store.Update(ctx, func(w Writer) error {
				if err := Put(w, K("scenario", "legacy-edit"), ScenarioHeader{Name: "Legacy Edit", Revision: 3, CashSource: &legacyCash}); err != nil {
					return err
				}
				if err := Put(w, K("assumption", "legacy-edit", "years"), assumption{Value: "20"}); err != nil {
					return err
				}
				return Put(w, K("account", "legacy-edit", "cash"), account{Value: `{"initialValue":1234}`})
			}); err != nil {
				t.Fatalf("seed raw pre-v13 scenario: %v", err)
			}

			if err := store.Update(ctx, func(w Writer) error {
				return Write(w, Scenario{
					ID:       "legacy-edit",
					Revision: 3,
					Input:    json.RawMessage(`{"years":22,"cash":{"initialValue":4567}}`),
				}, "")
			}); err != nil {
				t.Fatalf("edit pre-v13 scenario: %v", err)
			}

			// 7. Lazy pre-v13 seed on Link: seed raw legacy scenario at rev 2 with 0 rows in v1/scenario_rev.
			if err := store.Update(ctx, func(w Writer) error {
				if err := Put(w, K("scenario", "legacy-link"), ScenarioHeader{Name: "Legacy Link", Revision: 2}); err != nil {
					return err
				}
				return Put(w, K("assumption", "legacy-link", "years"), assumption{Value: "15"})
			}); err != nil {
				t.Fatalf("seed raw pre-v13 link scenario: %v", err)
			}

			if err := store.Update(ctx, func(w Writer) error {
				return Link(w, "legacy-link", "latest")
			}); err != nil {
				t.Fatalf("link pre-v13 scenario: %v", err)
			}

			if err := store.View(ctx, func(r Reader) error {
				editEnvs := decodeScenarioRevRows(t, r, "legacy-edit")
				if len(editEnvs) != 2 {
					t.Fatalf("legacy-edit rev count = %d, want 2 (lazy seed rev 3 + live rev 4)", len(editEnvs))
				}
				if editEnvs[0].Revision != "3" || editEnvs[0].RecordedAt != BackfillRecordedAt || editEnvs[0].EffectiveAt != BackfillFallbackEffectiveAt {
					t.Fatalf("legacy-edit seeded rev 3 = %+v", editEnvs[0])
				}
				if editEnvs[0].Payload.CashSource == nil || *editEnvs[0].Payload.CashSource != "opening" {
					t.Fatalf("legacy-edit seeded cash source = %v, want opening", editEnvs[0].Payload.CashSource)
				}
				var oldIn map[string]any
				if err := json.Unmarshal(editEnvs[0].Payload.Input, &oldIn); err != nil || oldIn["years"] != float64(20) {
					t.Fatalf("legacy-edit seeded input = %s (err=%v)", editEnvs[0].Payload.Input, err)
				}
				if editEnvs[1].Revision != "4" || editEnvs[1].EffectiveAt != today || editEnvs[1].Payload.CashSource != nil {
					t.Fatalf("legacy-edit live rev 4 = %+v", editEnvs[1])
				}
				var newIn map[string]any
				if err := json.Unmarshal(editEnvs[1].Payload.Input, &newIn); err != nil || newIn["years"] != float64(22) {
					t.Fatalf("legacy-edit live input = %s (err=%v)", editEnvs[1].Payload.Input, err)
				}

				linkEnvs := decodeScenarioRevRows(t, r, "legacy-link")
				if len(linkEnvs) != 2 {
					t.Fatalf("legacy-link rev count = %d, want 2 (lazy seed rev 2 + live rev 3)", len(linkEnvs))
				}
				if linkEnvs[0].Revision != "2" || linkEnvs[0].RecordedAt != BackfillRecordedAt || linkEnvs[0].EffectiveAt != BackfillFallbackEffectiveAt || linkEnvs[0].Payload.CashSource != nil {
					t.Fatalf("legacy-link seeded rev 2 = %+v", linkEnvs[0])
				}
				if linkEnvs[1].Revision != "3" || linkEnvs[1].EffectiveAt != today || linkEnvs[1].Payload.CashSource == nil || *linkEnvs[1].Payload.CashSource != "latest" {
					t.Fatalf("legacy-link live rev 3 = %+v", linkEnvs[1])
				}

				_, issues, err := VerifyReader(r, Version)
				if err != nil {
					return err
				}
				if len(issues) != 0 {
					t.Fatalf("VerifyReader after lazy seed issues = %+v, want 0", issues)
				}
				return nil
			}); err != nil {
				t.Fatalf("lazy seed view check: %v", err)
			}

			// 8. HouseholdSnapshot/v1 and storage.Copy round-trip parity.
			srcVerify, err := VerifyStore(ctx, target)
			if err != nil {
				t.Fatalf("VerifyStore(src): %v", err)
			}
			var snapBuf bytes.Buffer
			if _, err := ExportSnapshot(ctx, target, &snapBuf); err != nil {
				t.Fatalf("ExportSnapshot: %v", err)
			}
			snapDst, _ := registerMemoryStore(t)
			if _, err := ImportSnapshot(ctx, snapDst, bytes.NewReader(snapBuf.Bytes())); err != nil {
				t.Fatalf("ImportSnapshot: %v", err)
			}
			snapVerify, err := VerifyStore(ctx, snapDst)
			if err != nil {
				t.Fatalf("VerifyStore(snap): %v", err)
			}
			if !reflect.DeepEqual(srcVerify.Records, snapVerify.Records) {
				t.Fatalf("snapshot round-trip records mismatch:\nsrc=%+v\ndst=%+v", srcVerify.Records, snapVerify.Records)
			}
			copyDst, _ := registerMemoryStore(t)
			if err := Copy(ctx, target, copyDst); err != nil {
				t.Fatalf("Copy: %v", err)
			}
			copyVerify, err := VerifyStore(ctx, copyDst)
			if err != nil {
				t.Fatalf("VerifyStore(copy): %v", err)
			}
			if !reflect.DeepEqual(srcVerify.Records, copyVerify.Records) {
				t.Fatalf("copy round-trip records mismatch:\nsrc=%+v\ndst=%+v", srcVerify.Records, copyVerify.Records)
			}
		})
	}
}
