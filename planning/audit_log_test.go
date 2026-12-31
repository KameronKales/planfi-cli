package planning_test

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/internal/storage"
	"github.com/KameronKales/planfi-cli/planning"
)

func openAuditLogTestHousehold(t *testing.T, backend string) (*planning.Household, household.Store, string) {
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
		return h, st, ""
	case "sqlite":
		requireSQLite(t)
		path := filepath.Join(t.TempDir(), "audit-log.sqlite")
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
		return h, st, path
	default:
		t.Fatalf("unknown backend %q", backend)
		return nil, nil, ""
	}
}

func seedRawAuditRevision(
	t *testing.T,
	st household.Store,
	revCollection string,
	entityParts []string,
	rev int64,
	status storage.EnvelopeStatus,
	effectiveAt string,
	recordedAt string,
	actorEntityID string,
	sourceDocID string,
	proposalID string,
	payload json.RawMessage,
) {
	t.Helper()
	envJSON, err := storage.EncodeEnvelope(storage.VersionedEnvelope[json.RawMessage]{
		SchemaVersion: 1,
		Revision:      planning.RevisionFromInt64(rev).String(),
		Status:        status,
		EffectiveAt:   effectiveAt,
		RecordedAt:    recordedAt,
		ActorEntityID: actorEntityID,
		SourceDocID:   sourceDocID,
		ProposalID:    proposalID,
		Payload:       payload,
	})
	if err != nil {
		t.Fatalf("EncodeEnvelope(%s %v rev %d): %v", revCollection, entityParts, rev, err)
	}
	recBytes, err := json.Marshal(storage.RevisionRecord{
		Revision: rev,
		Envelope: string(envJSON),
	})
	if err != nil {
		t.Fatalf("marshal RevisionRecord: %v", err)
	}
	parts := append(slices.Clone(entityParts), storage.FormatRevisionKey(rev))
	if err := st.Update(t.Context(), func(tx household.Writer) error {
		return tx.Put(household.Key{Collection: revCollection, Parts: parts}, recBytes)
	}); err != nil {
		t.Fatalf("Put(%s %v): %v", revCollection, parts, err)
	}
}

func fileSHA256Hex(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile(%s): %v", path, err)
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func assertAuditInvalidPointer(t *testing.T, err error, wantPtr string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected invalid_input error at %q, got nil", wantPtr)
	}
	if !errors.Is(err, planning.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput, got %v", err)
	}
	gotPtr, ok := planning.InputPointer(err)
	if !ok || gotPtr != wantPtr {
		t.Fatalf("error JSON Pointer = (%q, %v), want (%q, true); err=%v", gotPtr, ok, wantPtr, err)
	}
}

func TestAuditLogRegistryCoverageAndNonEnvelopeExclusion(t *testing.T) {
	wantDomains := []string{
		"advisor-contact",
		"baseline-plan",
		"change-proposal",
		"close-policy",
		"data-source",
		"decision-record",
		"document-ref",
		"equity-grant",
		"estate-instrument",
		"evidence-ref",
		"exception-state",
		"extraction-intake",
		"household-currency-record",
		"household-entity",
		"household-goal",
		"household-life-event",
		"household-mandate",
		"hsa-receipt",
		"insurance-policy",
		"monthly-close",
		"other-asset",
		"ownership-edge",
		"private-business-k1",
		"quote",
		"real-estate-property",
		"scenario",
		"source-record",
		"standing-authorization",
		"standing-authorization-usage",
		"sync-coverage",
		"tax-year-position",
	}

	gotDomains := planning.AuditLogCoveredDomains()
	if !reflect.DeepEqual(gotDomains, wantDomains) {
		t.Fatalf("AuditLogCoveredDomains() = %v, want %v", gotDomains, wantDomains)
	}
	// Mutating returned slice must not mutate registry state.
	gotDomains[0] = "mutated"
	if planning.AuditLogCoveredDomains()[0] != "advisor-contact" {
		t.Fatalf("AuditLogCoveredDomains() returned shared backing slice")
	}

	specs := planning.AuditLogDomains()
	if len(specs) != len(wantDomains) {
		t.Fatalf("len(AuditLogDomains()) = %d, want %d", len(specs), len(wantDomains))
	}
	specMap := make(map[string][]string, len(specs))
	for _, spec := range specs {
		specMap[spec.Domain] = spec.KeyPartNames
	}
	if !reflect.DeepEqual(specMap["household-currency-record"], []string{"kind", "id"}) {
		t.Fatalf("household-currency-record key parts = %v, want [kind id]", specMap["household-currency-record"])
	}
	if !reflect.DeepEqual(specMap["ownership-edge"], []string{"assetRef"}) {
		t.Fatalf("ownership-edge key parts = %v, want [assetRef]", specMap["ownership-edge"])
	}
	if !reflect.DeepEqual(specMap["quote"], []string{"symbol"}) {
		t.Fatalf("quote key parts = %v, want [symbol]", specMap["quote"])
	}
	if !reflect.DeepEqual(specMap["other-asset"], []string{"id"}) {
		t.Fatalf("other-asset key parts = %v, want [id]", specMap["other-asset"])
	}
	if !reflect.DeepEqual(specMap["insurance-policy"], []string{"id"}) {
		t.Fatalf("insurance-policy key parts = %v, want [id]", specMap["insurance-policy"])
	}
	if !reflect.DeepEqual(specMap["household-mandate"], []string{"id"}) {
		t.Fatalf("household-mandate key parts = %v, want [id]", specMap["household-mandate"])
	}
	if !reflect.DeepEqual(specMap["monthly-close"], []string{"month"}) {
		t.Fatalf("monthly-close key parts = %v, want [month]", specMap["monthly-close"])
	}
	if !reflect.DeepEqual(specMap["change-proposal"], []string{"id"}) {
		t.Fatalf("change-proposal key parts = %v, want [id]", specMap["change-proposal"])
	}
	if !reflect.DeepEqual(specMap["decision-record"], []string{"id"}) {
		t.Fatalf("decision-record key parts = %v, want [id]", specMap["decision-record"])
	}
	if !reflect.DeepEqual(specMap["exception-state"], []string{"fingerprint"}) {
		t.Fatalf("exception-state key parts = %v, want [fingerprint]", specMap["exception-state"])
	}
	for _, dom := range []string{"baseline-plan", "household-goal", "household-life-event"} {
		if !reflect.DeepEqual(specMap[dom], []string{"id"}) {
			t.Fatalf("%s key parts = %v, want [id]", dom, specMap[dom])
		}
	}
	if !reflect.DeepEqual(specMap["data-source"], []string{"id"}) {
		t.Fatalf("data-source key parts = %v, want [id]", specMap["data-source"])
	}
	if !reflect.DeepEqual(specMap["source-record"], []string{"id"}) {
		t.Fatalf("source-record key parts = %v, want [id]", specMap["source-record"])
	}
	if !reflect.DeepEqual(specMap["sync-coverage"], []string{"id"}) {
		t.Fatalf("sync-coverage key parts = %v, want [id]", specMap["sync-coverage"])
	}
	if !reflect.DeepEqual(specMap["private-business-k1"], []string{"id"}) {
		t.Fatalf("private-business-k1 key parts = %v, want [id]", specMap["private-business-k1"])
	}
	if !reflect.DeepEqual(specMap["tax-year-position"], []string{"taxYear"}) {
		t.Fatalf("tax-year-position key parts = %v, want [taxYear]", specMap["tax-year-position"])
	}
	if !reflect.DeepEqual(specMap["evidence-ref"], []string{"id"}) {
		t.Fatalf("evidence-ref key parts = %v, want [id]", specMap["evidence-ref"])
	}
	if !reflect.DeepEqual(specMap["extraction-intake"], []string{"id"}) {
		t.Fatalf("extraction-intake key parts = %v, want [id]", specMap["extraction-intake"])
	}
	if !reflect.DeepEqual(specMap["close-policy"], []string{"id"}) {
		t.Fatalf("close-policy key parts = %v, want [id]", specMap["close-policy"])
	}
	if !reflect.DeepEqual(specMap["standing-authorization"], []string{"id"}) {
		t.Fatalf("standing-authorization key parts = %v, want [id]", specMap["standing-authorization"])
	}
	if !reflect.DeepEqual(specMap["standing-authorization-usage"], []string{"id"}) {
		t.Fatalf("standing-authorization-usage key parts = %v, want [id]", specMap["standing-authorization-usage"])
	}

	// Non-envelope collections (Budget, InvestmentAccount) must NOT fabricate audit rows.
	h, _, _ := openAuditLogTestHousehold(t, "memory")
	ctx := t.Context()

	if _, err := h.SetOpeningCash(ctx, "2026-05-01", planning.USDFromCents(1007), ""); err != nil {
		t.Fatalf("SetOpeningCash: %v", err)
	}
	if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID:          "ira-1",
			Name:        "Ren IRA",
			Owners:      []string{"Ren"},
			Institution: "Example Brokerage",
			Kind:        "traditional-ira",
			AsOf:        "2026-05-01",
			Balance:     planning.KnownBalance(planning.USDFromCents(5000000)),
		},
	}); err != nil {
		t.Fatalf("SaveInvestmentAccount: %v", err)
	}

	res, err := h.AuditLog(ctx, planning.AuditLogRequest{})
	if err != nil {
		t.Fatalf("AuditLog(empty): %v", err)
	}
	if res.Entries == nil || len(res.Entries) != 0 {
		t.Fatalf("Entries = %#v, want non-nil empty slice", res.Entries)
	}
	if !reflect.DeepEqual(res.CoveredDomains, wantDomains) {
		t.Fatalf("CoveredDomains = %v, want %v", res.CoveredDomains, wantDomains)
	}
	if res.NextCursor != "" {
		t.Fatalf("NextCursor = %q, want empty", res.NextCursor)
	}
	raw, err := json.Marshal(res)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	if !strings.Contains(string(raw), `"entries":[]`) {
		t.Fatalf("expected non-null empty entries array in JSON, got %s", raw)
	}
	if strings.Contains(string(raw), `"nextCursor"`) {
		t.Fatalf("expected nextCursor omitted on empty result, got %s", raw)
	}
}

func TestAuditLogAC2SeededFixturePaginationBoundariesAndRedaction(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			h, st, dbPath := openAuditLogTestHousehold(t, backend)
			ctx := t.Context()

			// AC-2 seeded fixture:
			// - Two+ domains sharing raw ID "home" (advisor-contact, document-ref, real-estate-property)
			// - Two+ revisions of one target (document-ref/home rev 1, rev 2, and rev 10 for numeric revision order)
			// - One tombstone (advisor-contact/home rev 2 tombstoned)
			// - One row with missing actor (real-estate-property/home rev 1)
			// - Backdated correction effective June 1 (2026-06-01) recorded July 1 (2026-07-01T12:00:00Z)
			// - Equal recordedAt timestamps for deterministic tie-breaking across domain, keyParts, and numeric revision
			const (
				tTie1  = "2026-06-15T10:00:00Z"
				tRev2  = "2026-06-20T09:30:00Z"
				tJuly1 = "2026-07-01T12:00:00Z"
				tJuly2 = "2026-07-02T00:00:00Z"
			)

			// Seed sensitive payload fields that MUST NEVER appear in AuditLog output or cursors.
			secretURI := "file:///private/vault/home-deed-secret.pdf"
			secretEmail := "pat-secret-cpa@example.test"
			secretPhone := "555-0199-SECRET"
			secretNotes := "CONFIDENTIAL_ADVISOR_NOTE_DO_NOT_LEAK"

			// 1. advisor-contact/home rev 1 @ tTie1 (active)
			seedRawAuditRevision(t, st, "v1/advisorcontactrev", []string{"home"}, 1,
				storage.EnvelopeStatusActive, "2026-06-15", tTie1,
				"ren", "deed-a", "prop-1",
				json.RawMessage(fmt.Sprintf(`{"id":"home","role":"estate_attorney","name":"Pat Counsel","firm":"North Law","email":%q,"phone":%q,"notes":%q,"linkedRefs":[]}`, secretEmail, secretPhone, secretNotes)),
			)
			// 2. document-ref/home rev 1 @ tTie1 (active, superseded by rev 2)
			seedRawAuditRevision(t, st, "v1/documentrefrev", []string{"home"}, 1,
				storage.EnvelopeStatusActive, "2026-06-15", tTie1,
				"ren", "deed-a", "prop-2",
				json.RawMessage(fmt.Sprintf(`{"id":"home","kind":"deed","title":"Secret Deed Title","uri":%q,"sha256":%q,"effectiveDate":"2026-06-15","linkedRefs":[]}`, secretURI, testDocSHA1)),
			)
			// 3. real-estate-property/home rev 1 @ tTie1 (active, MISSING actor & source)
			seedRawAuditRevision(t, st, "v1/realestate_rev", []string{"home"}, 1,
				storage.EnvelopeStatusActive, "2026-06-15", tTie1,
				"", "", "",
				json.RawMessage(`{"id":"home","name":"Secret Residence Name","kind":"primary_residence","purchaseDate":"2020-05-01","purchasePrice":"600000.00"}`),
			)
			// 4. document-ref/home rev 2 @ tRev2 (active)
			seedRawAuditRevision(t, st, "v1/documentrefrev", []string{"home"}, 2,
				storage.EnvelopeStatusActive, "2026-06-20", tRev2,
				"sam", "deed-a", "",
				json.RawMessage(fmt.Sprintf(`{"id":"home","kind":"deed","title":"Updated Deed","uri":%q,"sha256":%q,"effectiveDate":"2026-06-20","linkedRefs":[]}`, secretURI, testDocSHA2)),
			)
			// 5. document-ref/home rev 10 @ tRev2 (numeric rev 10 > rev 2 on equal recordedAt!)
			seedRawAuditRevision(t, st, "v1/documentrefrev", []string{"home"}, 10,
				storage.EnvelopeStatusActive, "2026-06-20", tRev2,
				"sam", "deed-a", "",
				json.RawMessage(fmt.Sprintf(`{"id":"home","kind":"deed","title":"Rev 10 Deed","uri":%q,"sha256":%q,"effectiveDate":"2026-06-20","linkedRefs":[]}`, secretURI, testDocSHA3)),
			)
			// 6. advisor-contact/home rev 2 @ tJuly1 (TOMBSTONED, backdated effectiveAt 2026-06-01, recorded July 1!)
			seedRawAuditRevision(t, st, "v1/advisorcontactrev", []string{"home"}, 2,
				storage.EnvelopeStatusTombstoned, "2026-06-01", tJuly1,
				"ren", "deed-a", "prop-tombstone",
				json.RawMessage(fmt.Sprintf(`{"id":"home","role":"estate_attorney","name":"Pat Counsel","email":%q,"linkedRefs":[]}`, secretEmail)),
			)
			// 7. household-currency-record/[posting, p-1] rev 1 @ tJuly1 (composite key, equal recordedAt to #6)
			seedRawAuditRevision(t, st, "v1/currency_rev", []string{"posting", "p-1"}, 1,
				storage.EnvelopeStatusActive, "2026-06-01", tJuly1,
				"ren", "stmt-eur-1", "",
				json.RawMessage(`{"id":"p-1","date":"2026-06-01","account":"eur-1","kind":"expense","amount":{"currency":"EUR","amount":"123.45"}}`),
			)
			// 8. household-currency-record/[posting, p-2] rev 1 @ tJuly1 (keyParts byte-order tie-break after p-1)
			seedRawAuditRevision(t, st, "v1/currency_rev", []string{"posting", "p-2"}, 1,
				storage.EnvelopeStatusActive, "2026-06-01", tJuly1,
				"ren", "stmt-eur-1", "",
				json.RawMessage(`{"id":"p-2","date":"2026-06-01","account":"eur-1","kind":"expense","amount":{"currency":"EUR","amount":"67.89"}}`),
			)
			// 9. document-ref/home rev 11 @ tJuly2 (upper boundary test: at tJuly2)
			seedRawAuditRevision(t, st, "v1/documentrefrev", []string{"home"}, 11,
				storage.EnvelopeStatusActive, "2026-07-02", tJuly2,
				"ren", "deed-b", "",
				json.RawMessage(fmt.Sprintf(`{"id":"home","kind":"deed","title":"July 2 Deed","uri":%q,"sha256":%q,"effectiveDate":"2026-07-02","linkedRefs":[]}`, secretURI, testDocSHA3)),
			)

			// Capture pre-read state, counts, and SQLite bytes to verify zero mutation.
			stateBefore, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatalf("StateSummary(before): %v", err)
			}
			docRevCountBefore := countCollectionRows(t, st, "v1/documentrefrev")
			advRevCountBefore := countCollectionRows(t, st, "v1/advisorcontactrev")
			var bytesBefore string
			if dbPath != "" {
				bytesBefore = fileSHA256Hex(t, dbPath)
			}

			// Expected canonical ascending order: (recordedAt, domain, keyParts, numeric revision).
			type wantTuple struct {
				domain        string
				keyParts      []string
				rev           string
				status        planning.EnvelopeStatus
				effectiveAt   string
				recordedAt    string
				actorEntityID string
				sourceDocID   string
				proposalID    string
			}
			wantAll := []wantTuple{
				{"advisor-contact", []string{"home"}, "1", planning.EnvelopeStatusActive, "2026-06-15", tTie1, "ren", "deed-a", "prop-1"},
				{"document-ref", []string{"home"}, "1", planning.EnvelopeStatusActive, "2026-06-15", tTie1, "ren", "deed-a", "prop-2"},
				{"real-estate-property", []string{"home"}, "1", planning.EnvelopeStatusActive, "2026-06-15", tTie1, "", "", ""},
				{"document-ref", []string{"home"}, "2", planning.EnvelopeStatusActive, "2026-06-20", tRev2, "sam", "deed-a", ""},
				{"document-ref", []string{"home"}, "10", planning.EnvelopeStatusActive, "2026-06-20", tRev2, "sam", "deed-a", ""},
				{"advisor-contact", []string{"home"}, "2", planning.EnvelopeStatusTombstoned, "2026-06-01", tJuly1, "ren", "deed-a", "prop-tombstone"},
				{"household-currency-record", []string{"posting", "p-1"}, "1", planning.EnvelopeStatusActive, "2026-06-01", tJuly1, "ren", "stmt-eur-1", ""},
				{"household-currency-record", []string{"posting", "p-2"}, "1", planning.EnvelopeStatusActive, "2026-06-01", tJuly1, "ren", "stmt-eur-1", ""},
				{"document-ref", []string{"home"}, "11", planning.EnvelopeStatusActive, "2026-07-02", tJuly2, "ren", "deed-b", ""},
			}

			assertEntries := func(t *testing.T, got []planning.AuditLogEntry, want []wantTuple) {
				t.Helper()
				if len(got) != len(want) {
					t.Fatalf("len(entries) = %d, want %d\ngot: %+v", len(got), len(want), got)
				}
				for i, w := range want {
					g := got[i]
					if g.TargetRef.Domain != w.domain ||
						!slices.Equal(g.TargetRef.KeyParts, w.keyParts) ||
						g.Revision.String() != w.rev ||
						g.Status != w.status ||
						g.EffectiveAt != w.effectiveAt ||
						g.RecordedAt != w.recordedAt ||
						g.ActorEntityID != w.actorEntityID ||
						g.SourceDocID != w.sourceDocID ||
						g.ProposalID != w.proposalID {
						t.Fatalf("entry[%d] = %+v, want %+v", i, g, w)
					}
				}
			}

			// Full default-limit query.
			full, err := h.AuditLog(ctx, planning.AuditLogRequest{})
			if err != nil {
				t.Fatalf("AuditLog(all): %v", err)
			}
			if err := full.Validate(); err != nil {
				t.Fatalf("full.Validate(): %v", err)
			}
			assertEntries(t, full.Entries, wantAll)
			if full.NextCursor != "" {
				t.Fatalf("full.NextCursor = %q, want empty", full.NextCursor)
			}
			if !reflect.DeepEqual(full.CoveredDomains, planning.AuditLogCoveredDomains()) {
				t.Fatalf("CoveredDomains mismatch: %v", full.CoveredDomains)
			}

			// Verify absent provenance omitted cleanly in JSON for the missing-actor row.
			missingActorJSON, err := json.Marshal(full.Entries[2])
			if err != nil {
				t.Fatalf("marshal missing-actor entry: %v", err)
			}
			for _, field := range []string{"actorEntityId", "sourceDocId", "proposalId"} {
				if strings.Contains(string(missingActorJSON), field) {
					t.Fatalf("expected %q omitted from missing-actor JSON, got %s", field, missingActorJSON)
				}
			}

			// Verify strict metadata-only redaction across full JSON output.
			fullJSON, err := json.Marshal(full)
			if err != nil {
				t.Fatalf("marshal full result: %v", err)
			}
			for _, forbidden := range []string{
				secretURI, secretEmail, secretPhone, secretNotes,
				testDocSHA1, testDocSHA2, testDocSHA3,
				"Secret Deed Title", "Secret Residence Name", "600000.00", "123.45",
			} {
				if strings.Contains(string(fullJSON), forbidden) {
					t.Fatalf("AuditLog JSON leaked forbidden payload/PII string %q", forbidden)
				}
			}

			// Lossless limit=1 pagination across the entire fixture.
			var paged []planning.AuditLogEntry
			var cursor string
			for step := 0; step < len(wantAll)+2; step++ {
				page, err := h.AuditLog(ctx, planning.AuditLogRequest{
					Limit: 1,
					After: cursor,
				})
				if err != nil {
					t.Fatalf("limit=1 page %d failed: %v", step, err)
				}
				if !reflect.DeepEqual(page.CoveredDomains, planning.AuditLogCoveredDomains()) {
					t.Fatalf("page %d CoveredDomains mismatch", step)
				}
				if len(page.Entries) != 1 {
					t.Fatalf("page %d len(Entries) = %d, want 1", step, len(page.Entries))
				}
				paged = append(paged, page.Entries[0])
				if page.NextCursor == "" {
					if step != len(wantAll)-1 {
						t.Fatalf("pagination ended early at step %d, want %d", step, len(wantAll)-1)
					}
					break
				}
				// Cursor itself must never leak payload/PII.
				rawCur, err := base64.RawURLEncoding.DecodeString(page.NextCursor)
				if err != nil {
					t.Fatalf("cursor not valid base64url: %v", err)
				}
				for _, forbidden := range []string{secretURI, secretEmail, secretPhone, secretNotes} {
					if strings.Contains(string(rawCur), forbidden) {
						t.Fatalf("cursor leaked forbidden string %q", forbidden)
					}
				}
				cursor = page.NextCursor
			}
			if !reflect.DeepEqual(paged, full.Entries) {
				t.Fatalf("limit=1 pagination mismatch:\ngot:  %+v\nwant: %+v", paged, full.Entries)
			}

			// Changing limit between pages with the same filter works cleanly.
			p1, err := h.AuditLog(ctx, planning.AuditLogRequest{Limit: 2})
			if err != nil || len(p1.Entries) != 2 || p1.NextCursor == "" {
				t.Fatalf("p1(limit=2) failed: len=%d next=%q err=%v", len(p1.Entries), p1.NextCursor, err)
			}
			p2, err := h.AuditLog(ctx, planning.AuditLogRequest{Limit: 4, After: p1.NextCursor})
			if err != nil || len(p2.Entries) != 4 || p2.NextCursor == "" {
				t.Fatalf("p2(limit=4) failed: len=%d next=%q err=%v", len(p2.Entries), p2.NextCursor, err)
			}
			if !reflect.DeepEqual(append(p1.Entries, p2.Entries...), full.Entries[:6]) {
				t.Fatalf("variable-limit pages mismatch")
			}

			// Exact page-boundary limit (len(matches) == limit) returns empty NextCursor.
			exactPage, err := h.AuditLog(ctx, planning.AuditLogRequest{Limit: len(wantAll)})
			if err != nil {
				t.Fatalf("AuditLog(exact limit=%d): %v", len(wantAll), err)
			}
			if len(exactPage.Entries) != len(wantAll) || exactPage.NextCursor != "" {
				t.Fatalf("exact boundary limit=%d: len=%d nextCursor=%q, want len=%d empty nextCursor", len(wantAll), len(exactPage.Entries), exactPage.NextCursor, len(wantAll))
			}

			// Half-open [recordedFrom, recordedUntil) interval:
			// [2026-07-01T12:00:00Z, 2026-07-02T00:00:00Z)
			// - includes lower bound tJuly1 (including backdated 2026-06-01 tombstone & currency records!)
			// - excludes upper bound tJuly2
			julyRange, err := h.AuditLog(ctx, planning.AuditLogRequest{
				RecordedFrom:  tJuly1,
				RecordedUntil: tJuly2,
			})
			if err != nil {
				t.Fatalf("AuditLog(julyRange): %v", err)
			}
			assertEntries(t, julyRange.Entries, wantAll[5:8])

			// Equivalent timezone offset for upper bound still excludes tJuly2.
			julyOffsetRange, err := h.AuditLog(ctx, planning.AuditLogRequest{
				RecordedFrom:  "2026-07-01T08:00:00-04:00", // == tJuly1
				RecordedUntil: "2026-07-01T20:00:00-04:00", // == tJuly2
			})
			if err != nil {
				t.Fatalf("AuditLog(julyOffsetRange): %v", err)
			}
			if !reflect.DeepEqual(julyOffsetRange.Entries, julyRange.Entries) {
				t.Fatalf("timezone-equivalent bounds produced different results")
			}

			// Backdated correction (effectiveAt 2026-06-01, recordedAt 2026-07-01T12:00:00Z)
			// is NOT returned by a June recordedAt window.
			juneRange, err := h.AuditLog(ctx, planning.AuditLogRequest{
				RecordedFrom:  "2026-06-01T00:00:00Z",
				RecordedUntil: "2026-07-01T00:00:00Z",
			})
			if err != nil {
				t.Fatalf("AuditLog(juneRange): %v", err)
			}
			assertEntries(t, juneRange.Entries, wantAll[0:5])

			// Locator-only query (echoing TargetRef verbatim separates domains sharing raw ID "home").
			docTarget := full.Entries[1].TargetRef
			docOnly, err := h.AuditLog(ctx, planning.AuditLogRequest{TargetRef: &docTarget})
			if err != nil {
				t.Fatalf("AuditLog(docTarget): %v", err)
			}
			assertEntries(t, docOnly.Entries, []wantTuple{wantAll[1], wantAll[3], wantAll[4], wantAll[8]})

			// Composite-key currency locator round-trip.
			curTarget := full.Entries[6].TargetRef
			curOnly, err := h.AuditLog(ctx, planning.AuditLogRequest{TargetRef: &curTarget})
			if err != nil {
				t.Fatalf("AuditLog(curTarget): %v", err)
			}
			assertEntries(t, curOnly.Entries, []wantTuple{wantAll[6]})

			// Conjunctive actor + source query (ren + deed-a) includes active + tombstoned across domains.
			actorSource, err := h.AuditLog(ctx, planning.AuditLogRequest{
				ActorEntityID: "ren",
				SourceDocID:   "deed-a",
			})
			if err != nil {
				t.Fatalf("AuditLog(actor+source): %v", err)
			}
			assertEntries(t, actorSource.Entries, []wantTuple{wantAll[0], wantAll[1], wantAll[5]})

			// Zero-match conjunctive query returns entries:[] and full coveredDomains.
			noMatch, err := h.AuditLog(ctx, planning.AuditLogRequest{
				ActorEntityID: "ren",
				SourceDocID:   "nonexistent-doc",
			})
			if err != nil {
				t.Fatalf("AuditLog(noMatch): %v", err)
			}
			if noMatch.Entries == nil || len(noMatch.Entries) != 0 {
				t.Fatalf("noMatch.Entries = %#v, want non-nil empty slice", noMatch.Entries)
			}
			if !reflect.DeepEqual(noMatch.CoveredDomains, planning.AuditLogCoveredDomains()) {
				t.Fatalf("noMatch.CoveredDomains mismatch")
			}
			if noMatch.NextCursor != "" {
				t.Fatalf("noMatch.NextCursor = %q, want empty", noMatch.NextCursor)
			}

			// Verify AuditLog succeeds on a read-only household wrapper.
			roH, err := planning.WithReadOnlyStore(st)
			if err != nil {
				t.Fatalf("WithReadOnlyStore: %v", err)
			}
			roRes, err := roH.AuditLog(ctx, planning.AuditLogRequest{})
			if err != nil {
				t.Fatalf("ReadOnly AuditLog: %v", err)
			}
			if !reflect.DeepEqual(roRes, full) {
				t.Fatalf("ReadOnly AuditLog result differed from writable store read")
			}

			// Verify zero mutation to store counts, digests, and SQLite file bytes.
			stateAfter, err := h.StateSummary(ctx)
			if err != nil {
				t.Fatalf("StateSummary(after): %v", err)
			}
			if !reflect.DeepEqual(stateAfter, stateBefore) {
				t.Fatalf("HouseholdState mutated by AuditLog:\nbefore=%+v\nafter=%+v", stateBefore, stateAfter)
			}
			if countCollectionRows(t, st, "v1/documentrefrev") != docRevCountBefore ||
				countCollectionRows(t, st, "v1/advisorcontactrev") != advRevCountBefore {
				t.Fatalf("revision collection counts mutated by AuditLog")
			}
			if dbPath != "" {
				if bytesAfter := fileSHA256Hex(t, dbPath); bytesAfter != bytesBefore {
					t.Fatalf("SQLite file bytes mutated by AuditLog: before=%s after=%s", bytesBefore, bytesAfter)
				}
			}
		})
	}
}

func TestAuditLogAllElevenDomainsEndToEndRoundTrip(t *testing.T) {
	planBytes, err := os.ReadFile(filepath.Join("..", "examples", "plan.json"))
	if err != nil {
		t.Fatalf("read examples/plan.json: %v", err)
	}
	var samplePlan planning.Plan
	if err := json.Unmarshal(planBytes, &samplePlan); err != nil {
		t.Fatalf("unmarshal examples/plan.json: %v", err)
	}

	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			h, st, _ := openAuditLogTestHousehold(t, backend)
			ctx := t.Context()

			// 1. quote
			vtiPrice, err := planning.ParseUnitPrice("250.25")
			if err != nil {
				t.Fatalf("ParseUnitPrice: %v", err)
			}
			if _, err := h.SaveQuotes(ctx, []planning.QuoteObservation{{
				Symbol: "VTI",
				Price:  vtiPrice,
				AsOf:   time.Date(2026, 5, 1, 16, 0, 0, 0, time.UTC),
				Source: "synthetic",
			}}); err != nil {
				t.Fatalf("SaveQuotes: %v", err)
			}

			// 2. scenario
			if _, err := h.CreateScenario(ctx, "base", samplePlan); err != nil {
				t.Fatalf("CreateScenario: %v", err)
			}

			// 3. equity-grant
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
					GrantDate:   "2025-01-15",
					TotalShares: shares100,
					VestingSchedule: []planning.EquityVestTranche{
						{ID: "t1", VestDate: "2026-01-15", Shares: shares100},
					},
				},
			}); err != nil {
				t.Fatalf("SaveEquityGrant: %v", err)
			}

			// 4. real-estate-property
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
				t.Fatalf("SaveRealEstateProperty: %v", err)
			}

			// 5. hsa-receipt (requires an active HSA investment account)
			if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
				Account: planning.InvestmentAccount{
					ID:          "hsa-1",
					Name:        "Ren HSA",
					Owners:      []string{"Ren Rivera"},
					Institution: "Example HSA",
					Kind:        "hsa",
					OpenedOn:    "2024-01-01",
					AsOf:        "2026-04-01",
					Balance:     planning.KnownBalance(planning.USDFromCents(500000)),
				},
			}); err != nil {
				t.Fatalf("SaveInvestmentAccount(hsa-1): %v", err)
			}
			if _, err := h.SaveHSAReceipt(ctx, planning.SaveHSAReceiptRequest{
				Receipt: planning.HSAReceipt{
					ID:           "rx-1",
					HSAAccountID: "hsa-1",
					ServiceDate:  "2026-04-10",
					Provider:     "Clinic",
					Amount:       planning.USDFromCents(12550),
				},
			}); err != nil {
				t.Fatalf("SaveHSAReceipt: %v", err)
			}

			// 6. household-currency-record (composite key [kind, id])
			if _, err := h.SetReportingCurrency(ctx, planning.ReportingCurrency{Currency: "EUR"}); err != nil {
				t.Fatalf("SetReportingCurrency: %v", err)
			}
			if _, err := h.SaveCurrencyBudgetRecords(ctx, planning.SaveCurrencyBudgetRecordsRequest{
				Accounts: []planning.CurrencyAccount{{
					ID:      "eur-chk",
					Date:    "2026-05-01",
					Opening: planning.CurrencyAmount{Currency: "EUR", Amount: "1500.25"},
				}},
			}); err != nil {
				t.Fatalf("SaveCurrencyBudgetRecords: %v", err)
			}

			// 7. household-entity
			if _, err := h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
				Payload: planning.HouseholdEntity{
					ID:          "ren",
					Kind:        planning.HouseholdEntityPerson,
					DisplayName: "Ren Rivera",
				},
				EffectiveAt: "2026-05-01",
			}); err != nil {
				t.Fatalf("SaveHouseholdEntity: %v", err)
			}

			// 8. estate-instrument
			if _, err := h.SaveEstateInstrument(ctx, planning.SaveEstateInstrumentRequest{
				Payload: planning.EstateInstrument{
					ID:          "will-ren",
					Kind:        planning.EstateInstrumentWill,
					SubjectRefs: []planning.AssetRef{"entity:ren"},
				},
				EffectiveAt: "2026-05-01",
			}); err != nil {
				t.Fatalf("SaveEstateInstrument: %v", err)
			}

			// 9. ownership-edge
			indTitle := planning.OwnershipTitle{
				Kind:       planning.OwnershipTitleIndividual,
				HolderRefs: []planning.AssetRef{"entity:ren"},
			}
			if _, err := h.SaveOwnershipEdge(ctx, planning.SaveOwnershipEdgeRequest{
				Payload: planning.OwnershipEdge{
					AssetRef:         "property:home",
					CurrentTitling:   indTitle,
					TargetTitling:    indTitle,
					FundingStatus:    planning.OwnershipFundingIntentionallyOutside,
					Owners:           []planning.OwnershipShare{{EntityRef: "entity:ren", Bps: 10000}},
					Beneficiaries:    planning.BeneficiaryDesignations{Applicability: planning.BeneficiaryApplicabilityNotApplicable},
					TransferEvidence: planning.TransferEvidenceNone,
					VerifiedAsOf:     "2026-05-01",
				},
				EffectiveAt: "2026-05-01",
			}); err != nil {
				t.Fatalf("SaveOwnershipEdge: %v", err)
			}

			// 10. document-ref (create + archive to verify both active and tombstone)
			docEnv, err := h.SaveDocumentRef(ctx, planning.SaveDocumentRefRequest{
				Payload: planning.DocumentRef{
					ID:            "deed-a",
					Kind:          planning.DocumentKindDeed,
					Title:         "Home Deed",
					URI:           "file:///demo/home-deed.pdf",
					SHA256:        testDocSHA1,
					EffectiveDate: "2026-05-01",
					LinkedRefs:    []planning.AssetRef{"property:home"},
				},
				EffectiveAt:   "2026-05-01",
				ActorEntityID: "ren",
			})
			if err != nil {
				t.Fatalf("SaveDocumentRef: %v", err)
			}
			if _, err := h.ArchiveDocumentRef(ctx, planning.ArchiveDocumentRefRequest{
				ID:               "deed-a",
				EffectiveAt:      "2026-05-02",
				ExpectedRevision: docEnv.Revision,
				ActorEntityID:    "ren",
			}); err != nil {
				t.Fatalf("ArchiveDocumentRef: %v", err)
			}

			// 11. advisor-contact
			if _, err := h.SaveAdvisorContact(ctx, planning.SaveAdvisorContactRequest{
				Payload: planning.AdvisorContact{
					ID:         "pat",
					Role:       planning.AdvisorRoleEstateAttorney,
					Name:       "Pat Counsel",
					LinkedRefs: []planning.AssetRef{"entity:ren"},
				},
				EffectiveAt:   "2026-05-01",
				ActorEntityID: "ren",
			}); err != nil {
				t.Fatalf("SaveAdvisorContact: %v", err)
			}

			// 12. other-asset (C3 revision collection)
			seedRawAuditRevision(t, st, "v1/otherassetrev", []string{"cedar-llc"}, 1,
				storage.EnvelopeStatusActive, "2026-05-01", "2026-05-01T12:00:00Z",
				"ren", "", "",
				json.RawMessage(`{"id":"cedar-llc","kind":"private_business","name":"Cedar Holdings LLC"}`),
			)

			// 13. insurance-policy (C4 revision collection)
			seedRawAuditRevision(t, st, "v1/insurancepolicyrev", []string{"pol-term-1"}, 1,
				storage.EnvelopeStatusActive, "2026-05-01", "2026-05-01T12:00:00Z",
				"ren", "", "",
				json.RawMessage(`{"id":"pol-term-1","kind":"term_life","carrier":"Synthetic Mutual Life","policyNumber":"POL-TERM-100","employerSponsored":false,"insuredEntityId":"alex","ownerEntityId":"alex","coverageAmount":{"currency":"USD","amount":"1000000.00"},"deductible":{"currency":"USD","amount":"0.00"},"annualPremium":{"currency":"USD","amount":"1450.25"},"renewalDate":"2026-10-01","termEndDate":"2041-10-01"}`),
			)

			// 14. household-mandate (C5 singleton revision collection)
			seedRawAuditRevision(t, st, "v1/householdmandaterev", []string{planning.HouseholdMandateDefaultID}, 1,
				storage.EnvelopeStatusActive, "2026-05-01", "2026-05-01T12:00:00Z",
				"ren", "", "",
				json.RawMessage(`{"cashReserveFloor":{"currency":"USD","amount":"25000.00"},"cashReserveTarget":{"currency":"USD","amount":"40000.00"},"monthlyInvestTarget":{"currency":"USD","amount":"2500.00"},"allocationTargets":[{"assetClass":"bonds","targetBps":3000,"bandBps":500},{"assetClass":"us_equity","targetBps":7000,"bandBps":500}],"maxSingleStockBps":1000,"minUmbrellaCoverageRatioBps":10000,"taxPriorityOrder":["emergency_cash","401k_match","hsa","taxable_brokerage"],"alertMaterialityUsd":{"currency":"USD","amount":"500.00"},"familyPriorities":[]}`),
			)

			// 15. change-proposal (C6 revision collection)
			seedRawAuditRevision(t, st, "v1/changeproposalrev", []string{"prop-1"}, 1,
				storage.EnvelopeStatusActive, "2026-05-01", "2026-05-01T12:00:00Z",
				"ren", "deed-a", "",
				json.RawMessage(`{"id":"prop-1","title":"Update records","summary":"Stage C6 update","status":"pending","proposedBy":"agent","proposedAt":"2026-05-01T12:00:00Z","effectiveAt":"2026-05-01","sourceDocumentRefId":"deed-a","operations":[]}`),
			)

			// 16. decision-record (C6 revision collection)
			seedRawAuditRevision(t, st, "v1/decisionrecordrev", []string{"dec-1"}, 1,
				storage.EnvelopeStatusActive, "2026-05-01", "2026-05-01T12:00:00Z",
				"ren", "deed-a", "prop-1",
				json.RawMessage(`{"id":"dec-1","title":"Keep reserve","summary":"Maintain cash buffer","rationale":"Matches mandate","status":"approved","decidedOn":"2026-05-01","approvedBy":["ren"],"alternatives":[],"linkedRefs":[]}`),
			)

			// 17. exception-state (C6 revision collection, keyed by fingerprint)
			seedRawAuditRevision(t, st, "v1/exceptionstaterev", []string{"opp:cash-reserve/2026"}, 1,
				storage.EnvelopeStatusActive, "2026-05-01", "2026-05-01T12:00:00Z",
				"ren", "", "",
				json.RawMessage(`{"fingerprint":"opp:cash-reserve/2026","status":"acknowledged","note":"Tracked in monthly review","updatedAt":"2026-05-01T12:00:00Z","updatedBy":"ren"}`),
			)

			// 18. monthly-close (C7 revision collection, keyed by month)
			seedRawAuditRevision(t, st, "v1/monthlycloserev", []string{"2026-04"}, 1,
				storage.EnvelopeStatusActive, "2026-04-30", "2026-05-01T12:00:00Z",
				"ren", "deed-a", "",
				json.RawMessage(`{"month":"2026-04","closedAt":"2026-05-01T12:00:00Z","asOf":"2026-05-01","sourceStateDigest":"`+strings.Repeat("a", 64)+`","balanceSheet":{"asOf":"2026-04-30","cash":{"currency":"USD","amount":"10000.00"},"investments":{"currency":"USD","amount":"0.00"},"debt":{"currency":"USD","amount":"0.00"},"realEstate":{"currency":"USD","amount":"0.00"},"otherAssets":{"currency":"USD","amount":"0.00"},"netWorth":{"currency":"USD","amount":"10000.00"},"liquidNetWorth":{"currency":"USD","amount":"10000.00"},"sleeves":[]},"gates":[]}`),
			)

			// 19. data-source (A1 revision collection, keyed by id)
			seedRawAuditRevision(t, st, "v1/datasourcerev", []string{"src-main"}, 1,
				storage.EnvelopeStatusActive, "2026-05-01", "2026-05-01T12:00:00Z",
				"ren", "deed-a", "",
				json.RawMessage(`{"id":"src-main","name":"Main Aggregator","kind":"aggregator","providerLabel":"simplefin","supportedDomains":["transactions"],"valuationPolicy":"observed","bindings":[]}`),
			)

			// 20. source-record (A1 revision collection, keyed by composite id)
			seedRawAuditRevision(t, st, "v1/sourcerecordrev", []string{"src-main|transactions|ext%7C001"}, 1,
				storage.EnvelopeStatusActive, "2026-05-01", "2026-05-01T12:00:00Z",
				"ren", "deed-a", "",
				json.RawMessage(`{"id":"src-main|transactions|ext%7C001","sourceId":"src-main","domain":"transactions","targetRef":"bank:checking","externalRecordId":"ext|001","state":"pending","effectiveDate":"2026-05-01","observedAt":"2026-05-01T11:55:00Z","importedAt":"2026-05-01T12:00:00Z","payloadHash":"`+strings.Repeat("b", 64)+`","amount":{"currency":"USD","amount":"-25.00"}}`),
			)

			// 21. sync-coverage (A1 revision collection, keyed by composite id)
			seedRawAuditRevision(t, st, "v1/synccoveragerev", []string{"src-main|transactions|bank:checking"}, 1,
				storage.EnvelopeStatusActive, "2026-05-01", "2026-05-01T12:00:00Z",
				"ren", "deed-a", "",
				json.RawMessage(`{"id":"src-main|transactions|bank:checking","sourceId":"src-main","domain":"transactions","targetRef":"bank:checking","status":"complete","coveredFrom":"2026-04-01","coveredThrough":"2026-05-01","lastSyncedAt":"2026-05-01T12:00:00Z"}`),
			)

			// 22. baseline-plan (C10 revision collection, keyed by id)
			seedRawAuditRevision(t, st, "v1/baselineplanrev", []string{"default"}, 1,
				storage.EnvelopeStatusActive, "2026-05-01", "2026-05-01T12:00:00Z",
				"ren", "deed-a", "",
				json.RawMessage(`{"id":"default","title":"Baseline Plan","status":"active","asOf":"2026-05-01"}`),
			)

			// 23. household-goal (C10 revision collection, keyed by id)
			seedRawAuditRevision(t, st, "v1/householdgoalrev", []string{"goal-retire"}, 1,
				storage.EnvelopeStatusActive, "2026-05-01", "2026-05-01T12:00:00Z",
				"ren", "deed-a", "",
				json.RawMessage(`{"id":"goal-retire","title":"Retirement","category":"retirement","priority":"essential","status":"active"}`),
			)

			// 24. household-life-event (C10 revision collection, keyed by id)
			seedRawAuditRevision(t, st, "v1/householdlifeeventrev", []string{"ev-sabbatical"}, 1,
				storage.EnvelopeStatusActive, "2026-05-01", "2026-05-01T12:00:00Z",
				"ren", "deed-a", "",
				json.RawMessage(`{"id":"ev-sabbatical","title":"Sabbatical","category":"sabbatical","status":"planned"}`),
			)

			// 25. private-business-k1 (C11 revision collection, keyed by id)
			seedRawAuditRevision(t, st, "v1/privatebusinessk1rev", []string{"k1-acme-2026"}, 1,
				storage.EnvelopeStatusActive, "2026-05-01", "2026-05-01T12:00:00Z",
				"ren", "deed-a", "",
				json.RawMessage(`{"id":"k1-acme-2026","assetId":"biz-acme","taxYear":2026,"entityForm":"partnership_1065","status":"final","activityType":"non_passive","items":{}}`),
			)

			// 26. tax-year-position (C11 revision collection, keyed by 4-digit taxYear)
			seedRawAuditRevision(t, st, "v1/taxyearpositionrev", []string{"2026"}, 1,
				storage.EnvelopeStatusActive, "2026-05-01", "2026-05-01T12:00:00Z",
				"ren", "deed-a", "",
				json.RawMessage(`{"taxYear":2026,"filingStatus":"married_joint"}`),
			)

			// 27. evidence-ref (C11 evidence revision collection, keyed by id)
			seedRawAuditRevision(t, st, planning.EvidenceRefRevisionCollection, []string{"ev-pol-1"}, 1,
				storage.EnvelopeStatusActive, "2026-05-01", "2026-05-01T12:00:00Z",
				"ren", "deed-a", "",
				json.RawMessage(`{"id":"ev-pol-1","targetRef":"policy:term-20y","fieldPath":"/coverageAmount"}`),
			)

			// 28. extraction-intake (C11 intake revision collection, keyed by id)
			seedRawAuditRevision(t, st, planning.ExtractionIntakeRevisionCollection, []string{"intake-pol-1"}, 1,
				storage.EnvelopeStatusActive, "2026-05-01", "2026-05-01T12:00:00Z",
				"ren", "deed-a", "",
				json.RawMessage(`{"id":"intake-pol-1","documentRefId":"deed-a"}`),
			)

			// 29. close-policy (A3 singleton close policy revision collection, keyed by id)
			seedRawAuditRevision(t, st, "v1/closepolicyrev", []string{"default"}, 1,
				storage.EnvelopeStatusActive, "2026-05-01", "2026-05-01T12:00:00Z",
				"ren", "deed-a", "",
				json.RawMessage(`{"reportingTimezone":"UTC","earliestEligibleDay":2,"targetCloseDay":5,"escalationDay":10,"requireFinancialCompleteness":true,"allowAuthorizedExceptions":true,"quoteMaxAgeDays":7}`),
			)

			// 30. standing-authorization (A3 grant revision collection, keyed by id)
			seedRawAuditRevision(t, st, planning.StandingAuthorizationRevisionCollection, []string{"grant-audit-1"}, 1,
				storage.EnvelopeStatusActive, "2026-05-01", "2026-05-01T12:00:00Z",
				"ren", "deed-a", "",
				json.RawMessage(`{"id":"grant-audit-1","title":"Monthly Close"}`),
			)

			// 31. standing-authorization-usage (A3 usage revision collection, keyed by id)
			seedRawAuditRevision(t, st, planning.StandingAuthUsageRevisionCollection, []string{"sau-0123456789abcdef0123456789abcdef"}, 1,
				storage.EnvelopeStatusActive, "2026-05-01", "2026-05-01T12:00:00Z",
				"ren", "deed-a", "",
				json.RawMessage(`{"id":"sau-0123456789abcdef0123456789abcdef","grantId":"grant-audit-1"}`),
			)

			res, err := h.AuditLog(ctx, planning.AuditLogRequest{Limit: 200})
			if err != nil {
				t.Fatalf("AuditLog(all covered domains): %v", err)
			}
			if err := res.Validate(); err != nil {
				t.Fatalf("res.Validate(): %v", err)
			}

			seenDomains := map[string]int{}
			for _, e := range res.Entries {
				seenDomains[e.TargetRef.Domain]++
			}
			for _, dom := range planning.AuditLogCoveredDomains() {
				if seenDomains[dom] == 0 {
					t.Fatalf("covered domain %q had 0 audit log entries; seen=%v", dom, seenDomains)
				}
			}

			// Verify verbatim targetRef echo round-trip for every entry (including composite keys!).
			seenTargets := map[string]bool{}
			for _, e := range res.Entries {
				key := e.TargetRef.Domain + ":" + strings.Join(e.TargetRef.KeyParts, "\x1f")
				if seenTargets[key] {
					continue
				}
				seenTargets[key] = true
				ref := e.TargetRef
				sub, err := h.AuditLog(ctx, planning.AuditLogRequest{TargetRef: &ref})
				if err != nil {
					t.Fatalf("echo TargetRef %+v failed: %v", ref, err)
				}
				if len(sub.Entries) == 0 {
					t.Fatalf("echo TargetRef %+v returned 0 entries", ref)
				}
				for _, se := range sub.Entries {
					if se.TargetRef.Domain != ref.Domain || !slices.Equal(se.TargetRef.KeyParts, ref.KeyParts) {
						t.Fatalf("echo TargetRef %+v returned mismatched entry %+v", ref, se.TargetRef)
					}
				}
			}

			// Explicitly verify composite key ["settings", "reporting"] and ["account", "eur-chk"].
			for _, kp := range [][]string{{"settings", "reporting"}, {"account", "eur-chk"}} {
				sub, err := h.AuditLog(ctx, planning.AuditLogRequest{
					TargetRef: &planning.AuditLogTargetRef{
						Domain:   "household-currency-record",
						KeyParts: kp,
					},
				})
				if err != nil {
					t.Fatalf("composite currency TargetRef %v failed: %v", kp, err)
				}
				if len(sub.Entries) != 1 || !slices.Equal(sub.Entries[0].TargetRef.KeyParts, kp) {
					t.Fatalf("composite currency TargetRef %v got %+v", kp, sub.Entries)
				}
			}
		})
	}
}

func TestAuditLogValidationDefaultLimitsAndCursorChecks(t *testing.T) {
	h, st, _ := openAuditLogTestHousehold(t, "memory")
	ctx := t.Context()

	// Seed 135 revisions (> auditLogScanBatchSize=128) to exercise multi-batch
	// collection scanning, default limit 50 (50+50+35), and max limit 200.
	baseTime := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	for i := 1; i <= 135; i++ {
		seedRawAuditRevision(t, st, "v1/documentrefrev", []string{fmt.Sprintf("doc-%03d", i)}, 1,
			storage.EnvelopeStatusActive, "2026-06-01", baseTime.Add(time.Duration(i)*time.Minute).Format(time.RFC3339),
			"ren", "src-1", "",
			json.RawMessage(fmt.Sprintf(`{"id":"doc-%03d"}`, i)),
		)
	}

	// Default limit (50) -> 50 + 50 + 35 across 3 pages.
	p1, err := h.AuditLog(ctx, planning.AuditLogRequest{})
	if err != nil {
		t.Fatalf("AuditLog default limit page 1: %v", err)
	}
	if len(p1.Entries) != 50 || p1.NextCursor == "" {
		t.Fatalf("default limit page 1 = len %d nextCursor=%q, want 50 + non-empty", len(p1.Entries), p1.NextCursor)
	}
	p2, err := h.AuditLog(ctx, planning.AuditLogRequest{After: p1.NextCursor})
	if err != nil {
		t.Fatalf("AuditLog default limit page 2: %v", err)
	}
	if len(p2.Entries) != 50 || p2.NextCursor == "" {
		t.Fatalf("default limit page 2 = len %d nextCursor=%q, want 50 + non-empty", len(p2.Entries), p2.NextCursor)
	}
	p3, err := h.AuditLog(ctx, planning.AuditLogRequest{After: p2.NextCursor})
	if err != nil {
		t.Fatalf("AuditLog default limit page 3: %v", err)
	}
	if len(p3.Entries) != 35 || p3.NextCursor != "" {
		t.Fatalf("default limit page 3 = len %d nextCursor=%q, want 35 + empty", len(p3.Entries), p3.NextCursor)
	}

	// Max limit 200 returns all 135 rows with empty nextCursor.
	all200, err := h.AuditLog(ctx, planning.AuditLogRequest{Limit: 200})
	if err != nil {
		t.Fatalf("AuditLog limit=200: %v", err)
	}
	if len(all200.Entries) != 135 || all200.NextCursor != "" {
		t.Fatalf("limit=200 = len %d nextCursor=%q, want 135 + empty", len(all200.Entries), all200.NextCursor)
	}
	joined := append(append(slices.Clone(p1.Entries), p2.Entries...), p3.Entries...)
	if !reflect.DeepEqual(joined, all200.Entries) {
		t.Fatalf("default-limit pages did not equal limit=200 full set")
	}

	// Validation errors with invalid_input + RFC 6901 JSON Pointer.
	_, err = h.AuditLog(ctx, planning.AuditLogRequest{
		TargetRef: &planning.AuditLogTargetRef{Domain: "budget", KeyParts: []string{"item-1"}},
	})
	assertAuditInvalidPointer(t, err, "/targetRef/domain")

	_, err = h.AuditLog(ctx, planning.AuditLogRequest{
		TargetRef: &planning.AuditLogTargetRef{Domain: "unknown-domain", KeyParts: []string{"x"}},
	})
	assertAuditInvalidPointer(t, err, "/targetRef/domain")

	// Wrong keyParts arity.
	_, err = h.AuditLog(ctx, planning.AuditLogRequest{
		TargetRef: &planning.AuditLogTargetRef{Domain: "document-ref", KeyParts: []string{"a", "b"}},
	})
	assertAuditInvalidPointer(t, err, "/targetRef/keyParts")

	_, err = h.AuditLog(ctx, planning.AuditLogRequest{
		TargetRef: &planning.AuditLogTargetRef{Domain: "household-currency-record", KeyParts: []string{"posting"}},
	})
	assertAuditInvalidPointer(t, err, "/targetRef/keyParts")

	_, err = h.AuditLog(ctx, planning.AuditLogRequest{
		TargetRef: &planning.AuditLogTargetRef{Domain: "household-currency-record", KeyParts: []string{"posting", "p1", "extra"}},
	})
	assertAuditInvalidPointer(t, err, "/targetRef/keyParts")

	_, err = h.AuditLog(ctx, planning.AuditLogRequest{
		TargetRef: &planning.AuditLogTargetRef{Domain: "document-ref", KeyParts: []string{}},
	})
	assertAuditInvalidPointer(t, err, "/targetRef/keyParts")

	// Empty and reversed recordedAt intervals.
	_, err = h.AuditLog(ctx, planning.AuditLogRequest{
		RecordedFrom:  "2026-07-01T00:00:00Z",
		RecordedUntil: "2026-07-01T00:00:00Z",
	})
	assertAuditInvalidPointer(t, err, "/recordedUntil")

	_, err = h.AuditLog(ctx, planning.AuditLogRequest{
		RecordedFrom:  "2026-07-01T02:00:00+02:00",
		RecordedUntil: "2026-07-01T00:00:00Z",
	})
	assertAuditInvalidPointer(t, err, "/recordedUntil")

	_, err = h.AuditLog(ctx, planning.AuditLogRequest{
		RecordedFrom:  "2026-07-02T00:00:00Z",
		RecordedUntil: "2026-07-01T00:00:00Z",
	})
	assertAuditInvalidPointer(t, err, "/recordedUntil")

	_, err = h.AuditLog(ctx, planning.AuditLogRequest{RecordedFrom: "2026-07-01"})
	assertAuditInvalidPointer(t, err, "/recordedFrom")

	_, err = h.AuditLog(ctx, planning.AuditLogRequest{RecordedUntil: "not-a-timestamp"})
	assertAuditInvalidPointer(t, err, "/recordedUntil")

	// Invalid limits.
	_, err = h.AuditLog(ctx, planning.AuditLogRequest{Limit: -1})
	assertAuditInvalidPointer(t, err, "/limit")

	_, err = h.AuditLog(ctx, planning.AuditLogRequest{Limit: 201})
	assertAuditInvalidPointer(t, err, "/limit")

	// Malformed cursors.
	malformedCursors := []string{
		"not!valid!base64",
		base64.RawURLEncoding.EncodeToString([]byte("not-json")),
		base64.RawURLEncoding.EncodeToString([]byte(`{"v":2,"f":"abc","t":"2026-06-01T00:00:00Z","d":"document-ref","k":["doc-001"],"r":1}`)),
		base64.RawURLEncoding.EncodeToString([]byte(`{"v":1,"f":"abc","t":"2026-06-01T00:00:00Z","d":"unknown","k":["doc-001"],"r":1}`)),
		base64.RawURLEncoding.EncodeToString([]byte(`{"v":1,"f":"abc","t":"2026-06-01T00:00:00Z","d":"document-ref","k":["a","b"],"r":1}`)),
		base64.RawURLEncoding.EncodeToString([]byte(`{"v":1,"f":"abc","t":"2026-06-01T00:00:00Z","d":"document-ref","k":["doc-001"],"r":0}`)),
		base64.RawURLEncoding.EncodeToString([]byte(`{"v":1,"f":"abc","t":"bad-time","d":"document-ref","k":["doc-001"],"r":1}`)),
		base64.RawURLEncoding.EncodeToString([]byte(`{"v":1,"f":"abc","t":"2026-06-01T00:00:00Z","d":"document-ref","k":["doc-001"],"r":1,"extra":true}`)),
	}
	for i, bad := range malformedCursors {
		_, err = h.AuditLog(ctx, planning.AuditLogRequest{After: bad})
		assertAuditInvalidPointer(t, err, "/after")
		_ = i
	}

	// Filter-mismatched cursors: cursor from unfiltered query rejected when any filter changes.
	validCursor := p1.NextCursor
	mismatchedReqs := []planning.AuditLogRequest{
		{ActorEntityID: "ren", After: validCursor},
		{SourceDocID: "src-1", After: validCursor},
		{RecordedFrom: "2026-06-01T00:00:00Z", After: validCursor},
		{RecordedUntil: "2026-06-02T00:00:00Z", After: validCursor},
		{TargetRef: &planning.AuditLogTargetRef{Domain: "document-ref", KeyParts: []string{"doc-001"}}, After: validCursor},
	}
	for _, req := range mismatchedReqs {
		_, err = h.AuditLog(ctx, req)
		assertAuditInvalidPointer(t, err, "/after")
	}

	// Cursor from filtered query rejected when filter is removed or altered.
	filteredPage, err := h.AuditLog(ctx, planning.AuditLogRequest{
		ActorEntityID: "ren",
		Limit:         1,
	})
	if err != nil || filteredPage.NextCursor == "" {
		t.Fatalf("filteredPage failed: next=%q err=%v", filteredPage.NextCursor, err)
	}
	_, err = h.AuditLog(ctx, planning.AuditLogRequest{After: filteredPage.NextCursor})
	assertAuditInvalidPointer(t, err, "/after")
	_, err = h.AuditLog(ctx, planning.AuditLogRequest{ActorEntityID: "sam", After: filteredPage.NextCursor})
	assertAuditInvalidPointer(t, err, "/after")
}

func TestAuditLogFailClosedOnCorruptAndUnsupportedEnvelopes(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			t.Run("unsupported_schema_version_fails_closed", func(t *testing.T) {
				h, st, _ := openAuditLogTestHousehold(t, backend)
				ctx := t.Context()

				// Seed a healthy earlier revision and an unsupported future-version revision.
				seedRawAuditRevision(t, st, "v1/documentrefrev", []string{"good-doc"}, 1,
					storage.EnvelopeStatusActive, "2026-05-01", "2026-05-01T10:00:00Z",
					"ren", "", "", json.RawMessage(`{"id":"good-doc"}`),
				)
				futureEnv := `{"schemaVersion":99,"revision":"1","status":"active","effectiveAt":"2026-06-01","recordedAt":"2026-06-01T10:00:00Z","payload":{"secret":"SHOULD_NOT_LEAK_IN_ERROR"}}`
				recBytes, err := json.Marshal(storage.RevisionRecord{Revision: 1, Envelope: futureEnv})
				if err != nil {
					t.Fatal(err)
				}
				if err := st.Update(ctx, func(tx household.Writer) error {
					return tx.Put(household.Key{
						Collection: "v1/currency_rev",
						Parts:      []string{"posting", "future-row", storage.FormatRevisionKey(1)},
					}, recBytes)
				}); err != nil {
					t.Fatal(err)
				}

				// Unfiltered query (even with limit=1 and a narrow filter excluding the future row's date) MUST fail closed!
				res, err := h.AuditLog(ctx, planning.AuditLogRequest{
					Limit:         1,
					RecordedFrom:  "2026-05-01T00:00:00Z",
					RecordedUntil: "2026-05-02T00:00:00Z",
				})
				if !errors.Is(err, planning.ErrUnsupportedSchemaVersion) {
					t.Fatalf("expected ErrUnsupportedSchemaVersion, got err=%v res=%+v", err, res)
				}
				if errors.Is(err, planning.ErrInvalidInput) {
					t.Fatalf("unsupported schema version must not be classified as ErrInvalidInput: %v", err)
				}
				if len(res.Entries) != 0 || res.NextCursor != "" {
					t.Fatalf("expected zero partial result on failure, got %+v", res)
				}
				if strings.Contains(err.Error(), "SHOULD_NOT_LEAK_IN_ERROR") {
					t.Fatalf("error message leaked payload secret: %v", err)
				}

				// Querying the unrelated healthy target directly succeeds because the corrupt row is outside that queried target.
				healthyOnly, err := h.AuditLog(ctx, planning.AuditLogRequest{
					TargetRef: &planning.AuditLogTargetRef{Domain: "document-ref", KeyParts: []string{"good-doc"}},
				})
				if err != nil {
					t.Fatalf("targeted query on healthy record failed: %v", err)
				}
				if len(healthyOnly.Entries) != 1 || healthyOnly.Entries[0].TargetRef.KeyParts[0] != "good-doc" {
					t.Fatalf("unexpected healthyOnly result: %+v", healthyOnly)
				}

				// Querying the future-version target directly fails closed.
				_, err = h.AuditLog(ctx, planning.AuditLogRequest{
					TargetRef: &planning.AuditLogTargetRef{Domain: "household-currency-record", KeyParts: []string{"posting", "future-row"}},
				})
				if !errors.Is(err, planning.ErrUnsupportedSchemaVersion) {
					t.Fatalf("targeted query on future row expected ErrUnsupportedSchemaVersion, got %v", err)
				}
			})

			t.Run("corrupt_envelope_json_and_revision_mismatch_fail_closed", func(t *testing.T) {
				cases := []struct {
					name       string
					revKey     int64
					recRev     int64
					rawEnvJSON string
				}{
					{
						name:       "missing_envelope_fields",
						revKey:     1,
						recRev:     1,
						rawEnvJSON: `{"schemaVersion":1,"revision":"1","status":"active"}`,
					},
					{
						name:       "active_null_payload",
						revKey:     1,
						recRev:     1,
						rawEnvJSON: `{"schemaVersion":1,"revision":"1","status":"active","effectiveAt":"2026-06-01","recordedAt":"2026-06-01T10:00:00Z","payload":null}`,
					},
					{
						name:       "record_revision_mismatch",
						revKey:     2,
						recRev:     1,
						rawEnvJSON: `{"schemaVersion":1,"revision":"2","status":"active","effectiveAt":"2026-06-01","recordedAt":"2026-06-01T10:00:00Z","payload":{"id":"bad"}}`,
					},
					{
						name:       "envelope_revision_mismatch",
						revKey:     2,
						recRev:     2,
						rawEnvJSON: `{"schemaVersion":1,"revision":"1","status":"active","effectiveAt":"2026-06-01","recordedAt":"2026-06-01T10:00:00Z","payload":{"id":"bad"}}`,
					},
					{
						name:       "unknown_envelope_field",
						revKey:     1,
						recRev:     1,
						rawEnvJSON: `{"schemaVersion":1,"revision":"1","status":"active","effectiveAt":"2026-06-01","recordedAt":"2026-06-01T10:00:00Z","extra":"boom","payload":{"id":"bad"}}`,
					},
					{
						name:       "corrupt_whitespace_actor_metadata",
						revKey:     1,
						recRev:     1,
						rawEnvJSON: `{"schemaVersion":1,"revision":"1","status":"active","effectiveAt":"2026-06-01","recordedAt":"2026-06-01T10:00:00Z","actorEntityId":" ren ","payload":{"id":"bad"}}`,
					},
				}

				for _, tc := range cases {
					t.Run(tc.name, func(t *testing.T) {
						h, st, _ := openAuditLogTestHousehold(t, backend)
						ctx := t.Context()

						seedRawAuditRevision(t, st, "v1/documentrefrev", []string{"healthy"}, 1,
							storage.EnvelopeStatusActive, "2026-05-01", "2026-05-01T10:00:00Z",
							"ren", "", "", json.RawMessage(`{"id":"healthy"}`),
						)
						recBytes, err := json.Marshal(storage.RevisionRecord{
							Revision: tc.recRev,
							Envelope: tc.rawEnvJSON,
						})
						if err != nil {
							t.Fatal(err)
						}
						if err := st.Update(ctx, func(tx household.Writer) error {
							return tx.Put(household.Key{
								Collection: "v1/advisorcontactrev",
								Parts:      []string{"bad", storage.FormatRevisionKey(tc.revKey)},
							}, recBytes)
						}); err != nil {
							t.Fatal(err)
						}

						res, err := h.AuditLog(ctx, planning.AuditLogRequest{Limit: 1})
						if err == nil {
							t.Fatalf("expected fail-closed error for %s, got result %+v", tc.name, res)
						}
						if errors.Is(err, planning.ErrInvalidInput) {
							t.Fatalf("stored corruption (%s) must not be classified as ErrInvalidInput: %v", tc.name, err)
						}
						if _, hasPtr := planning.InputPointer(err); hasPtr {
							t.Fatalf("stored corruption (%s) must not expose a caller InputPointer: %v", tc.name, err)
						}
						if len(res.Entries) != 0 || res.NextCursor != "" {
							t.Fatalf("expected zero partial result on error, got %+v", res)
						}
					})
				}
			})

			if backend == "memory" {
				t.Run("corrupt_non_json_and_bad_revision_key_fail_closed", func(t *testing.T) {
					// Corrupt non-JSON envelope string.
					h1, st1, _ := openAuditLogTestHousehold(t, "memory")
					ctx := t.Context()
					seedRawAuditRevision(t, st1, "v1/documentrefrev", []string{"ok"}, 1,
						storage.EnvelopeStatusActive, "2026-05-01", "2026-05-01T10:00:00Z",
						"ren", "", "", json.RawMessage(`{"id":"ok"}`),
					)
					badBytes, _ := json.Marshal(storage.RevisionRecord{Revision: 1, Envelope: "{not-valid-json"})
					if err := st1.Update(ctx, func(tx household.Writer) error {
						return tx.Put(household.Key{Collection: "v1/advisorcontactrev", Parts: []string{"bad", storage.FormatRevisionKey(1)}}, badBytes)
					}); err != nil {
						t.Fatal(err)
					}
					if res, err := h1.AuditLog(ctx, planning.AuditLogRequest{Limit: 1}); err == nil || len(res.Entries) != 0 {
						t.Fatalf("expected fail-closed error on non-JSON envelope, got res=%+v err=%v", res, err)
					}

					// Malformed non-20-digit revision key.
					h2, st2, _ := openAuditLogTestHousehold(t, "memory")
					validEnv, _ := storage.EncodeEnvelope(storage.VersionedEnvelope[json.RawMessage]{
						SchemaVersion: 1, Revision: "1", Status: storage.EnvelopeStatusActive,
						EffectiveAt: "2026-05-01", RecordedAt: "2026-05-01T10:00:00Z", Payload: json.RawMessage(`{"id":"bad"}`),
					})
					recBytes, _ := json.Marshal(storage.RevisionRecord{Revision: 1, Envelope: string(validEnv)})
					if err := st2.Update(ctx, func(tx household.Writer) error {
						return tx.Put(household.Key{Collection: "v1/advisorcontactrev", Parts: []string{"bad", "not-20-digits"}}, recBytes)
					}); err != nil {
						t.Fatal(err)
					}
					if res, err := h2.AuditLog(ctx, planning.AuditLogRequest{}); err == nil || len(res.Entries) != 0 {
						t.Fatalf("expected fail-closed error on malformed revision key, got res=%+v err=%v", res, err)
					}
				})
			}
		})
	}
}

func TestAuditLogOtherAssetRevisionsMetadataOnlyAndFailClosed(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			h, st, _ := openAuditLogTestHousehold(t, backend)
			ctx := t.Context()

			seedRawAuditRevision(t, st, "v1/otherassetrev", []string{"vault-cold"}, 1,
				storage.EnvelopeStatusActive, "2026-06-01", "2026-06-01T10:00:00Z",
				"ren", "doc-custody-2026", "prop-c3-1",
				json.RawMessage(`{"id":"vault-cold","kind":"crypto_custody","name":"Cold Vault","valuationUsd":{"currency":"USD","amount":"123456.78"},"valuedAsOf":"2026-06-01","custodyNote":"SUPER_PRIVATE_VAULT_LOCATION_MARKER"}`),
			)
			seedRawAuditRevision(t, st, "v1/otherassetrev", []string{"vault-cold"}, 2,
				storage.EnvelopeStatusTombstoned, "2026-06-02", "2026-06-02T11:30:00Z",
				"ren", "doc-close-2026", "prop-c3-2",
				nil,
			)

			res, err := h.AuditLog(ctx, planning.AuditLogRequest{
				TargetRef: &planning.AuditLogTargetRef{
					Domain:   "other-asset",
					KeyParts: []string{"vault-cold"},
				},
			})
			if err != nil {
				t.Fatalf("AuditLog(other-asset): %v", err)
			}
			if !slices.Contains(res.CoveredDomains, "other-asset") {
				t.Fatalf("coveredDomains missing other-asset: %v", res.CoveredDomains)
			}
			if len(res.Entries) != 2 {
				t.Fatalf("len(entries) = %d, want 2: %+v", len(res.Entries), res.Entries)
			}
			if res.Entries[0].TargetRef.Domain != "other-asset" || !slices.Equal(res.Entries[0].TargetRef.KeyParts, []string{"vault-cold"}) ||
				res.Entries[0].Revision != "1" || res.Entries[0].Status != planning.EnvelopeStatusActive ||
				res.Entries[0].ActorEntityID != "ren" || res.Entries[0].SourceDocID != "doc-custody-2026" || res.Entries[0].ProposalID != "prop-c3-1" {
				t.Fatalf("unexpected rev 1 entry: %+v", res.Entries[0])
			}
			if res.Entries[1].Revision != "2" || res.Entries[1].Status != planning.EnvelopeStatusTombstoned ||
				res.Entries[1].SourceDocID != "doc-close-2026" {
				t.Fatalf("unexpected rev 2 entry: %+v", res.Entries[1])
			}

			// Verify strictly metadata-only serialization: zero payload/custodyNote/valuation leakage.
			wire, err := json.Marshal(res)
			if err != nil {
				t.Fatal(err)
			}
			for _, forbidden := range []string{"SUPER_PRIVATE_VAULT_LOCATION_MARKER", "Cold Vault", "123456.78", "custodyNote", "payload"} {
				if strings.Contains(string(wire), forbidden) {
					t.Fatalf("AuditLog response leaked payload field %q: %s", forbidden, wire)
				}
			}

			// Corrupt future schemaVersion=99 in v1/otherassetrev must fail closed with zero partial results.
			futureEnv := `{"schemaVersion":99,"revision":"1","status":"active","effectiveAt":"2026-06-03","recordedAt":"2026-06-03T10:00:00Z","payload":{"id":"future-asset"}}`
			recBytes, err := json.Marshal(storage.RevisionRecord{Revision: 1, Envelope: futureEnv})
			if err != nil {
				t.Fatal(err)
			}
			if err := st.Update(ctx, func(tx household.Writer) error {
				return tx.Put(household.Key{
					Collection: "v1/otherassetrev",
					Parts:      []string{"future-asset", storage.FormatRevisionKey(1)},
				}, recBytes)
			}); err != nil {
				t.Fatal(err)
			}
			failRes, failErr := h.AuditLog(ctx, planning.AuditLogRequest{})
			if failErr == nil || len(failRes.Entries) != 0 {
				t.Fatalf("expected fail-closed error on future schemaVersion in otherassetrev, got res=%+v err=%v", failRes, failErr)
			}
		})
	}
}

func TestAuditLogInsurancePolicyRevisionsMetadataOnlyAndFailClosed(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			h, st, _ := openAuditLogTestHousehold(t, backend)
			ctx := t.Context()

			seedRawAuditRevision(t, st, "v1/insurancepolicyrev", []string{"pol-term-1"}, 1,
				storage.EnvelopeStatusActive, "2026-06-01", "2026-06-01T10:00:00Z",
				"ren", "doc-policy-dec-2026", "prop-c4-1",
				json.RawMessage(`{"id":"pol-term-1","kind":"term_life","carrier":"SECRET_CARRIER_MARKER","policyNumber":"SECRET_POL_NUM_9911","employerSponsored":false,"insuredEntityId":"alex","ownerEntityId":"alex","coverageAmount":{"currency":"USD","amount":"1000000.00"},"deductible":{"currency":"USD","amount":"0.00"},"annualPremium":{"currency":"USD","amount":"1450.25"},"renewalDate":"2026-10-01","termEndDate":"2041-10-01"}`),
			)
			seedRawAuditRevision(t, st, "v1/insurancepolicyrev", []string{"pol-term-1"}, 2,
				storage.EnvelopeStatusTombstoned, "2026-06-02", "2026-06-02T11:30:00Z",
				"ren", "doc-cancel-2026", "prop-c4-2",
				nil,
			)

			res, err := h.AuditLog(ctx, planning.AuditLogRequest{
				TargetRef: &planning.AuditLogTargetRef{
					Domain:   "insurance-policy",
					KeyParts: []string{"pol-term-1"},
				},
			})
			if err != nil {
				t.Fatalf("AuditLog(insurance-policy): %v", err)
			}
			if !slices.Contains(res.CoveredDomains, "insurance-policy") || len(res.CoveredDomains) != 31 {
				t.Fatalf("unexpected coveredDomains (want 31 including insurance-policy): %v", res.CoveredDomains)
			}
			if len(res.Entries) != 2 {
				t.Fatalf("len(entries) = %d, want 2: %+v", len(res.Entries), res.Entries)
			}
			if res.Entries[0].TargetRef.Domain != "insurance-policy" || !slices.Equal(res.Entries[0].TargetRef.KeyParts, []string{"pol-term-1"}) ||
				res.Entries[0].Revision != "1" || res.Entries[0].Status != planning.EnvelopeStatusActive ||
				res.Entries[0].ActorEntityID != "ren" || res.Entries[0].SourceDocID != "doc-policy-dec-2026" || res.Entries[0].ProposalID != "prop-c4-1" {
				t.Fatalf("unexpected rev 1 entry: %+v", res.Entries[0])
			}
			if res.Entries[1].Revision != "2" || res.Entries[1].Status != planning.EnvelopeStatusTombstoned ||
				res.Entries[1].SourceDocID != "doc-cancel-2026" {
				t.Fatalf("unexpected rev 2 entry: %+v", res.Entries[1])
			}

			// Verify strictly metadata-only serialization: zero carrier/policyNumber/coverage/payload leakage.
			wire, err := json.Marshal(res)
			if err != nil {
				t.Fatal(err)
			}
			for _, forbidden := range []string{"SECRET_CARRIER_MARKER", "SECRET_POL_NUM_9911", "1000000.00", "1450.25", "policyNumber", "payload"} {
				if strings.Contains(string(wire), forbidden) {
					t.Fatalf("AuditLog response leaked payload field %q: %s", forbidden, wire)
				}
			}

			// Corrupt future schemaVersion=99 in v1/insurancepolicyrev must fail closed with zero partial results.
			futureEnv := `{"schemaVersion":99,"revision":"1","status":"active","effectiveAt":"2026-06-03","recordedAt":"2026-06-03T10:00:00Z","payload":{"id":"future-pol"}}`
			recBytes, err := json.Marshal(storage.RevisionRecord{Revision: 1, Envelope: futureEnv})
			if err != nil {
				t.Fatal(err)
			}
			if err := st.Update(ctx, func(tx household.Writer) error {
				return tx.Put(household.Key{
					Collection: "v1/insurancepolicyrev",
					Parts:      []string{"future-pol", storage.FormatRevisionKey(1)},
				}, recBytes)
			}); err != nil {
				t.Fatal(err)
			}
			failRes, failErr := h.AuditLog(ctx, planning.AuditLogRequest{})
			if !errors.Is(failErr, planning.ErrUnsupportedSchemaVersion) || len(failRes.Entries) != 0 {
				t.Fatalf("expected fail-closed ErrUnsupportedSchemaVersion on future schemaVersion in insurancepolicyrev, got res=%+v err=%v", failRes, failErr)
			}
		})
	}
}

func TestAuditLogHouseholdMandateRevisionsMetadataOnlyAndFailClosed(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			h, st, _ := openAuditLogTestHousehold(t, backend)
			ctx := t.Context()

			seedRawAuditRevision(t, st, "v1/householdmandaterev", []string{planning.HouseholdMandateDefaultID}, 1,
				storage.EnvelopeStatusActive, "2026-06-01", "2026-06-01T10:00:00Z",
				"ren", "doc-ips-2026", "prop-c5-1",
				json.RawMessage(`{"cashReserveFloor":{"currency":"USD","amount":"25000.00"},"cashReserveTarget":{"currency":"USD","amount":"40000.00"},"monthlyInvestTarget":{"currency":"USD","amount":"2500.00"},"allocationTargets":[{"assetClass":"bonds","targetBps":3000,"bandBps":500},{"assetClass":"us_equity","targetBps":7000,"bandBps":500}],"maxSingleStockBps":1000,"minUmbrellaCoverageRatioBps":10000,"taxPriorityOrder":["emergency_cash","401k_match","hsa","taxable_brokerage"],"alertMaterialityUsd":{"currency":"USD","amount":"500.00"},"familyPriorities":["SECRET_FAMILY_PRIORITY_MARKER"]}`),
			)
			seedRawAuditRevision(t, st, "v1/householdmandaterev", []string{planning.HouseholdMandateDefaultID}, 2,
				storage.EnvelopeStatusTombstoned, "2026-06-02", "2026-06-02T11:30:00Z",
				"ren", "doc-ips-retire-2026", "prop-c5-2",
				nil,
			)

			res, err := h.AuditLog(ctx, planning.AuditLogRequest{
				TargetRef: &planning.AuditLogTargetRef{
					Domain:   "household-mandate",
					KeyParts: []string{planning.HouseholdMandateDefaultID},
				},
			})
			if err != nil {
				t.Fatalf("AuditLog(household-mandate): %v", err)
			}
			if !slices.Contains(res.CoveredDomains, "household-mandate") || len(res.CoveredDomains) != 31 {
				t.Fatalf("unexpected coveredDomains (want 31 including household-mandate): %v", res.CoveredDomains)
			}
			if len(res.Entries) != 2 {
				t.Fatalf("len(entries) = %d, want 2: %+v", len(res.Entries), res.Entries)
			}
			if res.Entries[0].TargetRef.Domain != "household-mandate" || !slices.Equal(res.Entries[0].TargetRef.KeyParts, []string{"default"}) ||
				res.Entries[0].Revision != "1" || res.Entries[0].Status != planning.EnvelopeStatusActive ||
				res.Entries[0].ActorEntityID != "ren" || res.Entries[0].SourceDocID != "doc-ips-2026" || res.Entries[0].ProposalID != "prop-c5-1" {
				t.Fatalf("unexpected rev 1 entry: %+v", res.Entries[0])
			}
			if res.Entries[1].Revision != "2" || res.Entries[1].Status != planning.EnvelopeStatusTombstoned ||
				res.Entries[1].SourceDocID != "doc-ips-retire-2026" {
				t.Fatalf("unexpected rev 2 entry: %+v", res.Entries[1])
			}

			// Verify strictly metadata-only serialization: zero payload values leaked.
			wire, err := json.Marshal(res)
			if err != nil {
				t.Fatal(err)
			}
			for _, forbidden := range []string{"SECRET_FAMILY_PRIORITY_MARKER", "25000.00", "40000.00", "cashReserveFloor", "familyPriorities", "payload"} {
				if strings.Contains(string(wire), forbidden) {
					t.Fatalf("AuditLog response leaked payload field %q: %s", forbidden, wire)
				}
			}

			// Future schemaVersion=2 in v1/householdmandaterev must fail closed with zero partial results.
			futureEnv := `{"schemaVersion":2,"revision":"3","status":"active","effectiveAt":"2026-06-03","recordedAt":"2026-06-03T10:00:00Z","payload":{}}`
			recBytes, err := json.Marshal(storage.RevisionRecord{Revision: 3, Envelope: futureEnv})
			if err != nil {
				t.Fatal(err)
			}
			if err := st.Update(ctx, func(tx household.Writer) error {
				return tx.Put(household.Key{
					Collection: "v1/householdmandaterev",
					Parts:      []string{planning.HouseholdMandateDefaultID, storage.FormatRevisionKey(3)},
				}, recBytes)
			}); err != nil {
				t.Fatal(err)
			}
			failRes, failErr := h.AuditLog(ctx, planning.AuditLogRequest{})
			if !errors.Is(failErr, planning.ErrUnsupportedSchemaVersion) || len(failRes.Entries) != 0 {
				t.Fatalf("expected fail-closed ErrUnsupportedSchemaVersion on future schemaVersion in householdmandaterev, got res=%+v err=%v", failRes, failErr)
			}
		})
	}
}

func TestAuditLogC6DomainsMetadataOnlyAndFailClosed(t *testing.T) {
	c6Cases := []struct {
		domain       string
		revCol       string
		key          string
		payload      string
		forbidden    []string
		futureSchema int
	}{
		{
			domain:       "change-proposal",
			revCol:       "v1/changeproposalrev",
			key:          "prop-c6-1",
			payload:      `{"id":"prop-c6-1","title":"SECRET_PROPOSAL_TITLE","summary":"SECRET_PROPOSAL_SUMMARY","status":"pending","proposedBy":"agent-secret","proposedAt":"2026-06-01T10:00:00Z","effectiveAt":"2026-06-01","sourceDocumentRefId":"doc-c6-1","operations":[]}`,
			forbidden:    []string{"SECRET_PROPOSAL_TITLE", "SECRET_PROPOSAL_SUMMARY", "agent-secret", "payload"},
			futureSchema: planning.ChangeProposalSchemaVersion + 1,
		},
		{
			domain:       "decision-record",
			revCol:       "v1/decisionrecordrev",
			key:          "dec-c6-1",
			payload:      `{"id":"dec-c6-1","title":"SECRET_DECISION_TITLE","summary":"SECRET_DECISION_SUMMARY","rationale":"SECRET_DECISION_RATIONALE","status":"approved","decidedOn":"2026-06-01","approvedBy":["ren"],"alternatives":[],"linkedRefs":[]}`,
			forbidden:    []string{"SECRET_DECISION_TITLE", "SECRET_DECISION_SUMMARY", "SECRET_DECISION_RATIONALE", "payload"},
			futureSchema: planning.DecisionRecordSchemaVersion + 1,
		},
		{
			domain:       "exception-state",
			revCol:       "v1/exceptionstaterev",
			key:          "opp:cash-reserve/2026",
			payload:      `{"fingerprint":"opp:cash-reserve/2026","status":"snoozed","snoozeUntil":"2026-07-01","note":"SECRET_EXCEPTION_NOTE","updatedAt":"2026-06-01T10:00:00Z","updatedBy":"ren"}`,
			forbidden:    []string{"SECRET_EXCEPTION_NOTE", "snoozeUntil", "payload"},
			futureSchema: planning.ExceptionStateSchemaVersion + 1,
		},
	}

	for _, backend := range []string{"memory", "sqlite"} {
		for _, tc := range c6Cases {
			t.Run(backend+"/"+tc.domain, func(t *testing.T) {
				h, st, _ := openAuditLogTestHousehold(t, backend)
				ctx := t.Context()

				seedRawAuditRevision(t, st, tc.revCol, []string{tc.key}, 1,
					storage.EnvelopeStatusActive, "2026-06-01", "2026-06-01T10:00:00Z",
					"ren", "doc-c6-1", "prop-origin-1",
					json.RawMessage(tc.payload),
				)
				seedRawAuditRevision(t, st, tc.revCol, []string{tc.key}, 2,
					storage.EnvelopeStatusTombstoned, "2026-06-02", "2026-06-02T11:30:00Z",
					"ren", "doc-c6-2", "prop-origin-2",
					nil,
				)

				res, err := h.AuditLog(ctx, planning.AuditLogRequest{
					TargetRef: &planning.AuditLogTargetRef{
						Domain:   tc.domain,
						KeyParts: []string{tc.key},
					},
				})
				if err != nil {
					t.Fatalf("AuditLog(%s): %v", tc.domain, err)
				}
				if !slices.Contains(res.CoveredDomains, tc.domain) || len(res.CoveredDomains) != 31 {
					t.Fatalf("unexpected coveredDomains (want 31 including %s): %v", tc.domain, res.CoveredDomains)
				}
				if len(res.Entries) != 2 {
					t.Fatalf("len(entries) = %d, want 2: %+v", len(res.Entries), res.Entries)
				}
				if res.Entries[0].TargetRef.Domain != tc.domain || !slices.Equal(res.Entries[0].TargetRef.KeyParts, []string{tc.key}) ||
					res.Entries[0].Revision != "1" || res.Entries[0].Status != planning.EnvelopeStatusActive ||
					res.Entries[0].ActorEntityID != "ren" || res.Entries[0].SourceDocID != "doc-c6-1" || res.Entries[0].ProposalID != "prop-origin-1" {
					t.Fatalf("unexpected rev 1 entry: %+v", res.Entries[0])
				}
				if res.Entries[1].Revision != "2" || res.Entries[1].Status != planning.EnvelopeStatusTombstoned ||
					res.Entries[1].SourceDocID != "doc-c6-2" || res.Entries[1].ProposalID != "prop-origin-2" {
					t.Fatalf("unexpected rev 2 entry: %+v", res.Entries[1])
				}

				wire, err := json.Marshal(res)
				if err != nil {
					t.Fatal(err)
				}
				for _, forbidden := range tc.forbidden {
					if strings.Contains(string(wire), forbidden) {
						t.Fatalf("AuditLog(%s) leaked forbidden field %q: %s", tc.domain, forbidden, wire)
					}
				}

				// Future schemaVersion > current must fail closed with zero partial results.
				futureEnv := fmt.Sprintf(`{"schemaVersion":%d,"revision":"3","status":"active","effectiveAt":"2026-06-03","recordedAt":"2026-06-03T10:00:00Z","payload":{}}`, tc.futureSchema)
				recBytes, err := json.Marshal(storage.RevisionRecord{Revision: 3, Envelope: futureEnv})
				if err != nil {
					t.Fatal(err)
				}
				if err := st.Update(ctx, func(tx household.Writer) error {
					return tx.Put(household.Key{
						Collection: tc.revCol,
						Parts:      []string{tc.key, storage.FormatRevisionKey(3)},
					}, recBytes)
				}); err != nil {
					t.Fatal(err)
				}
				failRes, failErr := h.AuditLog(ctx, planning.AuditLogRequest{})
				if !errors.Is(failErr, planning.ErrUnsupportedSchemaVersion) || len(failRes.Entries) != 0 {
					t.Fatalf("expected fail-closed ErrUnsupportedSchemaVersion on future schemaVersion in %s, got res=%+v err=%v", tc.revCol, failRes, failErr)
				}
			})
		}
	}
}

func TestAuditLogProposalIDFilterAndCursorStability(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			h, st, _ := openAuditLogTestHousehold(t, backend)
			ctx := t.Context()

			const (
				t1 = "2026-06-01T10:00:00Z"
				t2 = "2026-06-02T10:00:00Z"
				t3 = "2026-06-03T10:00:00Z"
				t4 = "2026-06-04T10:00:00Z"
			)

			// Seed revisions across domains with prop-alpha, prop-beta, and empty proposalId.
			seedRawAuditRevision(t, st, "v1/documentrefrev", []string{"doc-1"}, 1,
				storage.EnvelopeStatusActive, "2026-06-01", t1,
				"ren", "src-1", "prop-alpha",
				json.RawMessage(`{"id":"doc-1"}`),
			)
			seedRawAuditRevision(t, st, "v1/advisorcontactrev", []string{"adv-1"}, 1,
				storage.EnvelopeStatusActive, "2026-06-02", t2,
				"sam", "src-1", "prop-alpha",
				json.RawMessage(`{"id":"adv-1"}`),
			)
			seedRawAuditRevision(t, st, "v1/decisionrecordrev", []string{"dec-1"}, 1,
				storage.EnvelopeStatusActive, "2026-06-03", t3,
				"ren", "src-2", "prop-alpha",
				json.RawMessage(`{"id":"dec-1"}`),
			)
			seedRawAuditRevision(t, st, "v1/documentrefrev", []string{"doc-2"}, 1,
				storage.EnvelopeStatusActive, "2026-06-03", t3,
				"ren", "src-1", "prop-beta",
				json.RawMessage(`{"id":"doc-2"}`),
			)
			seedRawAuditRevision(t, st, "v1/exceptionstaterev", []string{"opp:cash/2026"}, 1,
				storage.EnvelopeStatusActive, "2026-06-04", t4,
				"ren", "src-1", "",
				json.RawMessage(`{"fingerprint":"opp:cash/2026"}`),
			)

			// 1. Standalone proposalId filter matches all 3 prop-alpha entries across domains in canonical order.
			alphaRes, err := h.AuditLog(ctx, planning.AuditLogRequest{ProposalID: "prop-alpha"})
			if err != nil {
				t.Fatalf("AuditLog(prop-alpha): %v", err)
			}
			if len(alphaRes.Entries) != 3 {
				t.Fatalf("prop-alpha len = %d, want 3: %+v", len(alphaRes.Entries), alphaRes.Entries)
			}
			for _, e := range alphaRes.Entries {
				if e.ProposalID != "prop-alpha" {
					t.Fatalf("unexpected entry proposalId = %q: %+v", e.ProposalID, e)
				}
			}

			// 2. Conjunctive proposalId + actorEntityId + sourceDocId + time window narrows accurately.
			conjRes, err := h.AuditLog(ctx, planning.AuditLogRequest{
				ProposalID:    "prop-alpha",
				ActorEntityID: "ren",
				SourceDocID:   "src-1",
				RecordedFrom:  t1,
				RecordedUntil: t3,
			})
			if err != nil {
				t.Fatalf("AuditLog(conjunctive): %v", err)
			}
			if len(conjRes.Entries) != 1 || conjRes.Entries[0].TargetRef.Domain != "document-ref" || !slices.Equal(conjRes.Entries[0].TargetRef.KeyParts, []string{"doc-1"}) {
				t.Fatalf("conjunctive proposalId entries = %+v, want only document-ref/doc-1", conjRes.Entries)
			}

			// 3. Zero-match proposalId returns non-nil empty slice and all 28 coveredDomains.
			noneRes, err := h.AuditLog(ctx, planning.AuditLogRequest{ProposalID: "prop-nonexistent"})
			if err != nil {
				t.Fatalf("AuditLog(prop-nonexistent): %v", err)
			}
			if noneRes.Entries == nil || len(noneRes.Entries) != 0 || len(noneRes.CoveredDomains) != 31 || noneRes.NextCursor != "" {
				t.Fatalf("zero-match proposalId result = %+v", noneRes)
			}

			// 4. Lossless limit=1 pagination with proposalId filter.
			var paged []planning.AuditLogEntry
			var cursor string
			for step := 0; step < 5; step++ {
				page, err := h.AuditLog(ctx, planning.AuditLogRequest{
					ProposalID: "prop-alpha",
					Limit:      1,
					After:      cursor,
				})
				if err != nil {
					t.Fatalf("prop-alpha page %d: %v", step, err)
				}
				paged = append(paged, page.Entries...)
				if page.NextCursor == "" {
					break
				}
				cursor = page.NextCursor
			}
			if !reflect.DeepEqual(paged, alphaRes.Entries) {
				t.Fatalf("proposalId pagination mismatch:\ngot:  %+v\nwant: %+v", paged, alphaRes.Entries)
			}

			// 5. Cursor hash stability & backward compatibility:
			// Construct a genuine pre-C6 empty-filter cursor hash (no "proposal" part) and verify it works
			// when ProposalID == "" and fails closed when ProposalID != "".
			preC6Hash := func() string {
				sum := sha256.New()
				writePart := func(label, val string) {
					fmt.Fprintf(sum, "%s:%d:%s\x00", label, len(val), val)
				}
				writePart("schema", "planfi-audit-log-cursor-v1")
				writePart("target", "none")
				writePart("actor", "")
				writePart("source", "")
				writePart("from", "")
				writePart("until", "")
				return base64.RawURLEncoding.EncodeToString(sum.Sum(nil))
			}()
			preC6CursorRaw, err := json.Marshal(struct {
				Version    int      `json:"v"`
				FilterHash string   `json:"f"`
				RecordedAt string   `json:"t"`
				Domain     string   `json:"d"`
				KeyParts   []string `json:"k"`
				Revision   int64    `json:"r"`
			}{
				Version:    1,
				FilterHash: preC6Hash,
				RecordedAt: t1,
				Domain:     "document-ref",
				KeyParts:   []string{"doc-1"},
				Revision:   1,
			})
			if err != nil {
				t.Fatal(err)
			}
			preC6Cursor := base64.RawURLEncoding.EncodeToString(preC6CursorRaw)

			// Pre-C6 empty-filter cursor works seamlessly when proposalId is omitted.
			unfilteredPage1, err := h.AuditLog(ctx, planning.AuditLogRequest{Limit: 1})
			if err != nil {
				t.Fatalf("unfiltered page 1: %v", err)
			}
			if unfilteredPage1.NextCursor != preC6Cursor {
				t.Fatalf("empty-filter cursor hash drifted from pre-C6 format:\ngot:  %q\nwant: %q", unfilteredPage1.NextCursor, preC6Cursor)
			}
			unfilteredPage2, err := h.AuditLog(ctx, planning.AuditLogRequest{Limit: 10, After: preC6Cursor})
			if err != nil {
				t.Fatalf("pre-C6 cursor rejected on empty proposalId query: %v", err)
			}
			if len(unfilteredPage2.Entries) != 4 {
				t.Fatalf("pre-C6 cursor remaining entries = %d, want 4", len(unfilteredPage2.Entries))
			}

			// Pre-C6 empty-filter cursor MUST be rejected when proposalId is supplied.
			_, err = h.AuditLog(ctx, planning.AuditLogRequest{ProposalID: "prop-alpha", After: preC6Cursor})
			assertAuditInvalidPointer(t, err, "/after")

			// Cursor minted with proposalId="prop-alpha" MUST be rejected when proposalId is omitted or changed.
			p1Alpha, err := h.AuditLog(ctx, planning.AuditLogRequest{ProposalID: "prop-alpha", Limit: 1})
			if err != nil || p1Alpha.NextCursor == "" {
				t.Fatalf("p1Alpha = (%+v, %v)", p1Alpha, err)
			}
			_, err = h.AuditLog(ctx, planning.AuditLogRequest{After: p1Alpha.NextCursor})
			assertAuditInvalidPointer(t, err, "/after")
			_, err = h.AuditLog(ctx, planning.AuditLogRequest{ProposalID: "prop-beta", After: p1Alpha.NextCursor})
			assertAuditInvalidPointer(t, err, "/after")

			// 6. Invalid proposalId fails closed with ErrInvalidInput at /proposalId.
			for _, bad := range []string{"   ", "bad\nid", strings.Repeat("p", planning.MaxDocumentIDChars+1)} {
				_, err := h.AuditLog(ctx, planning.AuditLogRequest{ProposalID: bad})
				assertAuditInvalidPointer(t, err, "/proposalId")
			}
			for _, badJSON := range []string{`{"proposalId":""}`, `{"proposalId":"   "}`, `{"proposalId":null}`} {
				var req planning.AuditLogRequest
				err := json.Unmarshal([]byte(badJSON), &req)
				assertAuditInvalidPointer(t, err, "/proposalId")
			}
		})
	}
}

func TestAuditLogC7MonthlyCloseRevisionsMetadataOnlyAndFailClosed(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			h, st, _ := openAuditLogTestHousehold(t, backend)
			ctx := t.Context()

			// 1. Seed minimal prerequisites (opening cash + reconciled month + active actor & doc)
			// and commit a real MonthlyClose with provenance and secret notes; trace via AuditLog.
			if _, err := h.SetOpeningCash(ctx, "2026-05-01", planning.USDFromCents(100000), ""); err != nil {
				t.Fatalf("SetOpeningCash: %v", err)
			}
			if _, err := h.ReconcileMonth(ctx, "2026-05", planning.USDFromCents(100000), ""); err != nil {
				t.Fatalf("ReconcileMonth(2026-05): %v", err)
			}
			if _, err := h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
				Payload:     planning.HouseholdEntity{ID: "ren", Kind: planning.HouseholdEntityPerson, DisplayName: "Ren"},
				EffectiveAt: "2026-01-01",
			}); err != nil {
				t.Fatalf("SaveHouseholdEntity: %v", err)
			}
			if _, err := h.SaveDocumentRef(ctx, planning.SaveDocumentRefRequest{
				Payload: planning.DocumentRef{
					ID:            "doc-may-close-2026",
					Kind:          planning.DocumentKindStatement,
					Title:         "May 2026 Close Statement",
					URI:           "file:///demo/may-2026-close.pdf",
					SHA256:        strings.Repeat("b", 64),
					EffectiveDate: "2026-05-31",
					LinkedRefs:    []planning.AssetRef{"entity:ren"},
				},
				EffectiveAt: "2026-05-31",
			}); err != nil {
				t.Fatalf("SaveDocumentRef: %v", err)
			}

			closedEnv, err := h.CloseMonth(ctx, planning.CloseMonthRequest{
				Month:         "2026-05",
				AsOf:          "2026-06-01",
				ActorEntityID: "ren",
				SourceDocID:   "doc-may-close-2026",
				ProposalID:    "prop-c7-close-1",
				Notes:         "SECRET_CLOSE_NOTE_BODY",
			})
			if err != nil {
				t.Fatalf("CloseMonth(2026-05): %v", err)
			}
			if closedEnv.Revision != "1" {
				t.Fatalf("CloseMonth revision = %q, want 1", closedEnv.Revision)
			}

			// Append a tombstoned rev 2 directly to verify multi-revision + tombstone coverage.
			seedRawAuditRevision(t, st, "v1/monthlycloserev", []string{"2026-05"}, 2,
				storage.EnvelopeStatusTombstoned, "2026-06-02", "2026-06-02T11:30:00Z",
				"ren", "doc-may-close-void", "prop-c7-close-2",
				nil,
			)

			res, err := h.AuditLog(ctx, planning.AuditLogRequest{
				TargetRef: &planning.AuditLogTargetRef{
					Domain:   "monthly-close",
					KeyParts: []string{"2026-05"},
				},
			})
			if err != nil {
				t.Fatalf("AuditLog(monthly-close): %v", err)
			}
			if !slices.Contains(res.CoveredDomains, "monthly-close") || len(res.CoveredDomains) != 31 {
				t.Fatalf("unexpected coveredDomains (want 31 including monthly-close): %v", res.CoveredDomains)
			}
			if len(res.Entries) != 2 {
				t.Fatalf("len(entries) = %d, want 2: %+v", len(res.Entries), res.Entries)
			}
			// Find rev 1 and rev 2 (CloseMonth records wall-clock now, so check by revision).
			byRev := map[string]planning.AuditLogEntry{}
			for _, e := range res.Entries {
				byRev[e.Revision.String()] = e
			}
			rev1, ok1 := byRev["1"]
			rev2, ok2 := byRev["2"]
			if !ok1 || !ok2 {
				t.Fatalf("expected rev 1 and rev 2 entries, got %+v", res.Entries)
			}
			if rev1.TargetRef.Domain != "monthly-close" || !slices.Equal(rev1.TargetRef.KeyParts, []string{"2026-05"}) ||
				rev1.Status != planning.EnvelopeStatusActive || rev1.EffectiveAt != "2026-05-31" ||
				rev1.ActorEntityID != "ren" || rev1.SourceDocID != "doc-may-close-2026" || rev1.ProposalID != "prop-c7-close-1" {
				t.Fatalf("unexpected rev 1 entry: %+v", rev1)
			}
			if rev2.Status != planning.EnvelopeStatusTombstoned ||
				rev2.SourceDocID != "doc-may-close-void" || rev2.ProposalID != "prop-c7-close-2" {
				t.Fatalf("unexpected rev 2 entry: %+v", rev2)
			}

			// Verify strictly metadata-only serialization: zero payload values or notes leaked.
			wire, err := json.Marshal(res)
			if err != nil {
				t.Fatal(err)
			}
			for _, forbidden := range []string{"SECRET_CLOSE_NOTE_BODY", "balanceSheet", "netWorth", "payload"} {
				if strings.Contains(string(wire), forbidden) {
					t.Fatalf("AuditLog(monthly-close) leaked forbidden field %q: %s", forbidden, wire)
				}
			}

			// Wrong keyParts count fails closed with ErrInvalidInput at /targetRef/keyParts.
			_, err = h.AuditLog(ctx, planning.AuditLogRequest{
				TargetRef: &planning.AuditLogTargetRef{
					Domain:   "monthly-close",
					KeyParts: []string{"2026-05", "extra"},
				},
			})
			assertAuditInvalidPointer(t, err, "/targetRef/keyParts")

			// Future schemaVersion > MonthlyCloseSchemaVersion fails closed with zero partial results.
			futureEnv := fmt.Sprintf(`{"schemaVersion":%d,"revision":"3","status":"active","effectiveAt":"2026-06-03","recordedAt":"2026-06-03T10:00:00Z","payload":{}}`, planning.MonthlyCloseSchemaVersion+1)
			recBytes, err := json.Marshal(storage.RevisionRecord{Revision: 3, Envelope: futureEnv})
			if err != nil {
				t.Fatal(err)
			}
			if err := st.Update(ctx, func(tx household.Writer) error {
				return tx.Put(household.Key{
					Collection: "v1/monthlycloserev",
					Parts:      []string{"2026-05", storage.FormatRevisionKey(3)},
				}, recBytes)
			}); err != nil {
				t.Fatal(err)
			}
			failRes, failErr := h.AuditLog(ctx, planning.AuditLogRequest{})
			if !errors.Is(failErr, planning.ErrUnsupportedSchemaVersion) || len(failRes.Entries) != 0 {
				t.Fatalf("expected fail-closed ErrUnsupportedSchemaVersion on future schemaVersion in v1/monthlycloserev, got res=%+v err=%v", failRes, failErr)
			}
		})
	}
}

func TestAuditLogA1DataSourceDomains(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			h, st, _ := openAuditLogTestHousehold(t, backend)
			ctx := t.Context()

			// Seed active C0 provenance entities/docs and a checking bank account target.
			if _, err := h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
				Payload:     planning.HouseholdEntity{ID: "ren", Kind: planning.HouseholdEntityPerson, DisplayName: "Ren"},
				EffectiveAt: "2026-01-01",
			}); err != nil {
				t.Fatalf("SaveHouseholdEntity: %v", err)
			}
			if _, err := h.SaveDocumentRef(ctx, planning.SaveDocumentRefRequest{
				Payload: planning.DocumentRef{
					ID:            "doc-a1-feed",
					Kind:          planning.DocumentKindStatement,
					Title:         "A1 Feed Attestation",
					URI:           "file:///demo/a1-feed.pdf",
					SHA256:        strings.Repeat("c", 64),
					EffectiveDate: "2026-07-01",
					LinkedRefs:    []planning.AssetRef{"entity:ren"},
				},
				EffectiveAt: "2026-07-01",
			}); err != nil {
				t.Fatalf("SaveDocumentRef: %v", err)
			}
			if _, err := h.SaveManualPosting(ctx, planning.ManualPostingRequest{
				ID:          "seed-chk",
				Destination: "checking-1",
				Date:        "2026-06-01",
				Amount:      planning.USDFromCents(10000),
				Payee:       "Opening",
				Category:    "income",
			}); err != nil {
				t.Fatalf("SaveManualPosting: %v", err)
			}

			// 1. DataSource via public SaveDataSource (rev 1) + ArchiveDataSource (rev 2 tombstone).
			savedDS, err := h.SaveDataSource(ctx, planning.SaveDataSourceRequest{
				EffectiveAt:   "2026-07-01",
				ActorEntityID: "ren",
				SourceDocID:   "doc-a1-feed",
				ProposalID:    "prop-a1-ds-1",
				Payload: planning.DataSource{
					ID:               "src-a1-audit",
					Name:             "A1 Audit Source",
					Kind:             planning.DataSourceKindAggregator,
					ProviderLabel:    "simplefin",
					SupportedDomains: []planning.DataSourceDomain{planning.DataSourceDomainTransactions},
					ValuationPolicy:  planning.ValuationPolicyObserved,
					Notes:            "SECRET_DATASOURCE_NOTES_BODY",
					Bindings: []planning.AccountSourceBinding{{
						TargetRef:         "bank:checking-1",
						ExternalAccountID: "acct-secret-9999",
						BankAccountKind:   planning.BankAccountKindDeposit,
						BankID:            "BANK-1",
						SupportedDomains:  []planning.DataSourceDomain{planning.DataSourceDomainTransactions},
						DomainAuthority:   map[planning.DataSourceDomain]int{planning.DataSourceDomainTransactions: 20},
					}},
				},
			})
			if err != nil {
				t.Fatalf("SaveDataSource: %v", err)
			}

			// 2. SourceRecord via public IngestNormalizedBatch (pending rev 1).
			if _, err := h.IngestNormalizedBatch(ctx, planning.IngestNormalizedBatchRequest{
				SourceID:      "src-a1-audit",
				ImportedAt:    "2026-07-01T12:05:00Z",
				EffectiveAt:   "2026-07-01",
				ActorEntityID: "ren",
				SourceDocID:   "doc-a1-feed",
				ProposalID:    "prop-a1-sr-1",
				BankTransactions: []planning.NormalizedBankTransaction{{
					ExternalRecordID: "ext-audit-1",
					TargetRef:        "bank:checking-1",
					Status:           planning.SourceRecordStatePending,
					EffectiveDate:    "2026-07-01",
					AuthorizedDate:   "2026-07-01",
					Amount:           planning.USDFromCents(-1999),
					Payee:            "SECRET_MERCHANT_PAYEE",
					BankKind:         "POS",
					ObservedAt:       "2026-07-01T12:00:00Z",
				}},
			}); err != nil {
				t.Fatalf("IngestNormalizedBatch: %v", err)
			}

			// Archive DataSource to verify rev 2 tombstone visibility in audit-log.
			if _, err := h.ArchiveDataSource(ctx, planning.ArchiveDataSourceRequest{
				ID:               "src-a1-audit",
				EffectiveAt:      "2026-07-02",
				ExpectedRevision: savedDS.Revision,
				ActorEntityID:    "ren",
				SourceDocID:      "doc-a1-feed",
				ProposalID:       "prop-a1-ds-2",
			}); err != nil {
				t.Fatalf("ArchiveDataSource: %v", err)
			}

			// 3. SyncCoverage rev 1 active + rev 2 tombstoned.
			scKey := "src-a1-audit|transactions|bank:checking-1"
			seedRawAuditRevision(t, st, "v1/synccoveragerev", []string{scKey}, 1,
				storage.EnvelopeStatusActive, "2026-07-01", "2026-07-01T12:10:00Z",
				"ren", "doc-a1-feed", "prop-a1-sc-1",
				json.RawMessage(`{"id":"`+scKey+`","sourceId":"src-a1-audit","domain":"transactions","targetRef":"bank:checking-1","status":"partial_failure","errorCode":"RATE_LIMIT","errorMessage":"SECRET_ERROR_MESSAGE_BODY","lastSyncedAt":"2026-07-01T12:10:00Z"}`),
			)
			seedRawAuditRevision(t, st, "v1/synccoveragerev", []string{scKey}, 2,
				storage.EnvelopeStatusTombstoned, "2026-07-02", "2026-07-02T12:10:00Z",
				"ren", "doc-a1-feed", "prop-a1-sc-2",
				nil,
			)

			// Verify each A1 domain filter returns expected entries, 28 coveredDomains, and zero payload leaks.
			dsRes, err := h.AuditLog(ctx, planning.AuditLogRequest{
				TargetRef: &planning.AuditLogTargetRef{Domain: "data-source", KeyParts: []string{"src-a1-audit"}},
			})
			if err != nil {
				t.Fatalf("AuditLog(data-source): %v", err)
			}
			if !slices.Contains(dsRes.CoveredDomains, "data-source") || len(dsRes.CoveredDomains) != 31 {
				t.Fatalf("unexpected coveredDomains (want 31 including data-source): %v", dsRes.CoveredDomains)
			}
			if len(dsRes.Entries) != 2 {
				t.Fatalf("data-source entries = %d, want 2: %+v", len(dsRes.Entries), dsRes.Entries)
			}
			if dsRes.Entries[0].Revision != "1" || dsRes.Entries[0].Status != planning.EnvelopeStatusActive || dsRes.Entries[0].ProposalID != "prop-a1-ds-1" ||
				dsRes.Entries[1].Revision != "2" || dsRes.Entries[1].Status != planning.EnvelopeStatusTombstoned || dsRes.Entries[1].ProposalID != "prop-a1-ds-2" {
				t.Fatalf("unexpected data-source entries: %+v", dsRes.Entries)
			}

			srKey := "src-a1-audit|transactions|ext-audit-1"
			srRes, err := h.AuditLog(ctx, planning.AuditLogRequest{
				TargetRef: &planning.AuditLogTargetRef{Domain: "source-record", KeyParts: []string{srKey}},
			})
			if err != nil {
				t.Fatalf("AuditLog(source-record): %v", err)
			}
			if len(srRes.CoveredDomains) != 31 || len(srRes.Entries) != 1 || srRes.Entries[0].Revision != "1" || srRes.Entries[0].ProposalID != "prop-a1-sr-1" {
				t.Fatalf("unexpected source-record audit result: %+v", srRes)
			}

			scRes, err := h.AuditLog(ctx, planning.AuditLogRequest{
				TargetRef: &planning.AuditLogTargetRef{Domain: "sync-coverage", KeyParts: []string{scKey}},
			})
			if err != nil {
				t.Fatalf("AuditLog(sync-coverage): %v", err)
			}
			if len(scRes.CoveredDomains) != 31 || len(scRes.Entries) != 2 ||
				scRes.Entries[0].Status != planning.EnvelopeStatusActive || scRes.Entries[1].Status != planning.EnvelopeStatusTombstoned {
				t.Fatalf("unexpected sync-coverage audit result: %+v", scRes)
			}

			// Verify strictly metadata-only serialization across all 3 A1 domains.
			allA1, err := h.AuditLog(ctx, planning.AuditLogRequest{SourceDocID: "doc-a1-feed"})
			if err != nil {
				t.Fatalf("AuditLog(sourceDocId=doc-a1-feed): %v", err)
			}
			if len(allA1.Entries) != 5 {
				t.Fatalf("len(allA1.Entries) = %d, want 5: %+v", len(allA1.Entries), allA1.Entries)
			}
			wire, err := json.Marshal(allA1)
			if err != nil {
				t.Fatal(err)
			}
			for _, forbidden := range []string{"SECRET_DATASOURCE_NOTES_BODY", "acct-secret-9999", "SECRET_MERCHANT_PAYEE", "SECRET_ERROR_MESSAGE_BODY", "payload"} {
				if strings.Contains(string(wire), forbidden) {
					t.Fatalf("AuditLog(A1) leaked forbidden field %q: %s", forbidden, wire)
				}
			}

			// Wrong keyParts count fails closed with ErrInvalidInput at /targetRef/keyParts.
			for _, dom := range []string{"data-source", "source-record", "sync-coverage"} {
				_, err = h.AuditLog(ctx, planning.AuditLogRequest{
					TargetRef: &planning.AuditLogTargetRef{
						Domain:   dom,
						KeyParts: []string{"part-1", "extra"},
					},
				})
				assertAuditInvalidPointer(t, err, "/targetRef/keyParts")
			}

			// Future schemaVersion > 1 in each A1 revision collection fails closed with zero partial results.
			for _, tc := range []struct {
				revCol    string
				key       string
				schemaVer int
			}{
				{"v1/datasourcerev", "src-future", planning.DataSourceSchemaVersion + 1},
				{"v1/synccoveragerev", "src-future|transactions|bank:checking-1", planning.SyncCoverageSchemaVersion + 1},
				{"v1/sourcerecordrev", "src-future|transactions|ext-future", planning.SourceRecordSchemaVersion + 1},
			} {
				hFut, stFut, _ := openAuditLogTestHousehold(t, backend)
				futureEnv := fmt.Sprintf(`{"schemaVersion":%d,"revision":"1","status":"active","effectiveAt":"2026-07-03","recordedAt":"2026-07-03T10:00:00Z","payload":{}}`, tc.schemaVer)
				recBytes, err := json.Marshal(storage.RevisionRecord{Revision: 1, Envelope: futureEnv})
				if err != nil {
					t.Fatal(err)
				}
				if err := stFut.Update(ctx, func(tx household.Writer) error {
					return tx.Put(household.Key{
						Collection: tc.revCol,
						Parts:      []string{tc.key, storage.FormatRevisionKey(1)},
					}, recBytes)
				}); err != nil {
					t.Fatal(err)
				}
				failRes, failErr := hFut.AuditLog(ctx, planning.AuditLogRequest{})
				if !errors.Is(failErr, planning.ErrUnsupportedSchemaVersion) || len(failRes.Entries) != 0 {
					t.Fatalf("expected fail-closed ErrUnsupportedSchemaVersion on future schemaVersion in %s, got res=%+v err=%v", tc.revCol, failRes, failErr)
				}
			}
		})
	}
}

func TestAuditLogC10PlanningDomains(t *testing.T) {
	ctx := t.Context()

	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			h, st, _ := openAuditLogTestHousehold(t, backend)

			// Seed active + tombstoned C0 revisions across all 3 C10 revision collections
			// containing sensitive sentinel notes and local file URIs.
			seedRawAuditRevision(t, st, "v1/householdgoalrev", []string{"goal-1"}, 1,
				storage.EnvelopeStatusActive, "2026-07-01", "2026-07-01T10:00:00Z",
				"ren", "doc-c10-plan", "prop-c10-1",
				json.RawMessage(`{"id":"goal-1","title":"College","notes":"SECRET_GOAL_NOTE","uri":"file:///private/plan.pdf"}`),
			)
			seedRawAuditRevision(t, st, "v1/householdgoalrev", []string{"goal-1"}, 2,
				storage.EnvelopeStatusTombstoned, "2026-07-02", "2026-07-02T10:00:00Z",
				"ren", "doc-c10-plan", "prop-c10-2",
				nil,
			)

			seedRawAuditRevision(t, st, "v1/householdlifeeventrev", []string{"ev-1"}, 1,
				storage.EnvelopeStatusActive, "2026-07-01", "2026-07-01T11:00:00Z",
				"ren", "doc-c10-plan", "prop-c10-1",
				json.RawMessage(`{"id":"ev-1","title":"Sabbatical","notes":"SECRET_EVENT_NOTE","uri":"file:///private/plan.pdf"}`),
			)
			seedRawAuditRevision(t, st, "v1/householdlifeeventrev", []string{"ev-1"}, 2,
				storage.EnvelopeStatusTombstoned, "2026-07-02", "2026-07-02T11:00:00Z",
				"ren", "doc-c10-plan", "prop-c10-2",
				nil,
			)

			seedRawAuditRevision(t, st, "v1/baselineplanrev", []string{"default"}, 1,
				storage.EnvelopeStatusActive, "2026-07-01", "2026-07-01T12:00:00Z",
				"ren", "doc-c10-plan", "prop-c10-1",
				json.RawMessage(`{"id":"default","title":"Baseline","notes":"SECRET_PLAN_NOTE","uri":"file:///private/plan.pdf"}`),
			)
			seedRawAuditRevision(t, st, "v1/baselineplanrev", []string{"default"}, 2,
				storage.EnvelopeStatusTombstoned, "2026-07-02", "2026-07-02T12:00:00Z",
				"ren", "doc-c10-plan", "prop-c10-2",
				nil,
			)

			// 1. Verify 28 sorted coveredDomains and per-domain TargetRef queries.
			for _, tc := range []struct {
				domain string
				id     string
			}{
				{"baseline-plan", "default"},
				{"household-goal", "goal-1"},
				{"household-life-event", "ev-1"},
			} {
				res, err := h.AuditLog(ctx, planning.AuditLogRequest{
					TargetRef: &planning.AuditLogTargetRef{Domain: tc.domain, KeyParts: []string{tc.id}},
				})
				if err != nil {
					t.Fatalf("AuditLog(%s): %v", tc.domain, err)
				}
				if len(res.CoveredDomains) != 31 || !slices.IsSorted(res.CoveredDomains) || !slices.Contains(res.CoveredDomains, tc.domain) {
					t.Fatalf("unexpected coveredDomains for %s: %v", tc.domain, res.CoveredDomains)
				}
				if len(res.Entries) != 2 {
					t.Fatalf("%s entries = %d, want 2: %+v", tc.domain, len(res.Entries), res.Entries)
				}
				if res.Entries[0].Revision != "1" || res.Entries[0].Status != planning.EnvelopeStatusActive ||
					res.Entries[0].ActorEntityID != "ren" || res.Entries[0].SourceDocID != "doc-c10-plan" || res.Entries[0].ProposalID != "prop-c10-1" ||
					res.Entries[1].Revision != "2" || res.Entries[1].Status != planning.EnvelopeStatusTombstoned ||
					res.Entries[1].ActorEntityID != "ren" || res.Entries[1].SourceDocID != "doc-c10-plan" || res.Entries[1].ProposalID != "prop-c10-2" {
					t.Fatalf("unexpected %s entries: %+v", tc.domain, res.Entries)
				}
			}

			// 2. Verify unfiltered, actor/source/proposal filters, limit=1 cursor pagination, and zero sentinel/payload leakage.
			unfiltered, err := h.AuditLog(ctx, planning.AuditLogRequest{Limit: 50})
			if err != nil {
				t.Fatalf("AuditLog(unfiltered): %v", err)
			}
			if len(unfiltered.Entries) != 6 || len(unfiltered.CoveredDomains) != 31 {
				t.Fatalf("unfiltered = (%d entries, %d domains), want (6, 31)", len(unfiltered.Entries), len(unfiltered.CoveredDomains))
			}
			byProp, err := h.AuditLog(ctx, planning.AuditLogRequest{
				ActorEntityID: "ren",
				SourceDocID:   "doc-c10-plan",
				ProposalID:    "prop-c10-1",
			})
			if err != nil {
				t.Fatalf("AuditLog(conjunctive): %v", err)
			}
			if len(byProp.Entries) != 3 {
				t.Fatalf("conjunctive filter entries = %d, want 3: %+v", len(byProp.Entries), byProp.Entries)
			}

			var paged []planning.AuditLogEntry
			cursor := ""
			for step := 0; step < 10; step++ {
				page, err := h.AuditLog(ctx, planning.AuditLogRequest{Limit: 1, After: cursor})
				if err != nil {
					t.Fatalf("AuditLog(page %d): %v", step, err)
				}
				paged = append(paged, page.Entries...)
				if page.NextCursor == "" {
					break
				}
				cursor = page.NextCursor
			}
			if !reflect.DeepEqual(paged, unfiltered.Entries) {
				t.Fatalf("limit=1 pagination mismatch:\ngot:  %+v\nwant: %+v", paged, unfiltered.Entries)
			}

			wire, err := json.Marshal(unfiltered)
			if err != nil {
				t.Fatal(err)
			}
			for _, forbidden := range []string{"SECRET_GOAL_NOTE", "SECRET_EVENT_NOTE", "SECRET_PLAN_NOTE", "file:///private/plan.pdf", "payload"} {
				if strings.Contains(string(wire), forbidden) {
					t.Fatalf("AuditLog(C10) leaked forbidden string %q: %s", forbidden, wire)
				}
			}

			// 3. Wrong keyParts count fails closed with ErrInvalidInput at /targetRef/keyParts.
			for _, dom := range []string{"baseline-plan", "household-goal", "household-life-event"} {
				_, err = h.AuditLog(ctx, planning.AuditLogRequest{
					TargetRef: &planning.AuditLogTargetRef{Domain: dom, KeyParts: []string{"id-1", "extra"}},
				})
				assertAuditInvalidPointer(t, err, "/targetRef/keyParts")
			}

			// 4. Future schemaVersion > 1 in each C10 revision collection fails closed with zero partial results.
			for _, tc := range []struct {
				revCol string
				key    string
			}{
				{"v1/householdgoalrev", "goal-future"},
				{"v1/householdlifeeventrev", "ev-future"},
				{"v1/baselineplanrev", "plan-future"},
			} {
				hFut, stFut, _ := openAuditLogTestHousehold(t, backend)
				futureEnv := `{"schemaVersion":2,"revision":"1","status":"active","effectiveAt":"2026-07-03","recordedAt":"2026-07-03T10:00:00Z","payload":{}}`
				recBytes, err := json.Marshal(storage.RevisionRecord{Revision: 1, Envelope: futureEnv})
				if err != nil {
					t.Fatal(err)
				}
				if err := stFut.Update(ctx, func(tx household.Writer) error {
					return tx.Put(household.Key{
						Collection: tc.revCol,
						Parts:      []string{tc.key, storage.FormatRevisionKey(1)},
					}, recBytes)
				}); err != nil {
					t.Fatal(err)
				}
				failRes, failErr := hFut.AuditLog(ctx, planning.AuditLogRequest{})
				if !errors.Is(failErr, planning.ErrUnsupportedSchemaVersion) || len(failRes.Entries) != 0 {
					t.Fatalf("expected fail-closed ErrUnsupportedSchemaVersion on future schemaVersion in %s, got res=%+v err=%v", tc.revCol, failRes, failErr)
				}
			}
		})
	}
}

func TestAuditLogC11TaxDomains(t *testing.T) {
	ctx := t.Context()

	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			h, st, _ := openAuditLogTestHousehold(t, backend)

			// Seed active + tombstoned C0 revisions across both C11 revision collections
			// containing sensitive sentinel notes and local file URIs.
			seedRawAuditRevision(t, st, "v1/taxyearpositionrev", []string{"2026"}, 1,
				storage.EnvelopeStatusActive, "2026-04-15", "2026-04-15T10:00:00Z",
				"ren", "doc-1040-2025", "prop-c11-1",
				json.RawMessage(`{"taxYear":2026,"filingStatus":"married_joint","notes":"SECRET_TAX_POS_NOTE","uri":"file:///private/tax2026.pdf"}`),
			)
			seedRawAuditRevision(t, st, "v1/taxyearpositionrev", []string{"2026"}, 2,
				storage.EnvelopeStatusTombstoned, "2026-07-02", "2026-07-02T10:00:00Z",
				"ren", "doc-1040-2025", "prop-c11-2",
				nil,
			)

			seedRawAuditRevision(t, st, "v1/privatebusinessk1rev", []string{"k1-acme-2026"}, 1,
				storage.EnvelopeStatusActive, "2026-04-15", "2026-04-15T11:00:00Z",
				"ren", "doc-k1-2026", "prop-c11-1",
				json.RawMessage(`{"id":"k1-acme-2026","assetId":"biz-acme","taxYear":2026,"entityForm":"partnership_1065","status":"final","activityType":"non_passive","items":{},"notes":"SECRET_K1_NOTE"}`),
			)
			seedRawAuditRevision(t, st, "v1/privatebusinessk1rev", []string{"k1-acme-2026"}, 2,
				storage.EnvelopeStatusTombstoned, "2026-07-02", "2026-07-02T11:00:00Z",
				"ren", "doc-k1-2026", "prop-c11-2",
				nil,
			)

			// 1. Verify 28 sorted coveredDomains and per-domain TargetRef queries.
			for _, tc := range []struct {
				domain string
				key    string
				docID  string
			}{
				{"tax-year-position", "2026", "doc-1040-2025"},
				{"private-business-k1", "k1-acme-2026", "doc-k1-2026"},
			} {
				res, err := h.AuditLog(ctx, planning.AuditLogRequest{
					TargetRef: &planning.AuditLogTargetRef{Domain: tc.domain, KeyParts: []string{tc.key}},
				})
				if err != nil {
					t.Fatalf("AuditLog(%s): %v", tc.domain, err)
				}
				if len(res.CoveredDomains) != 31 || !slices.IsSorted(res.CoveredDomains) || !slices.Contains(res.CoveredDomains, tc.domain) {
					t.Fatalf("unexpected coveredDomains for %s: %v", tc.domain, res.CoveredDomains)
				}
				if len(res.Entries) != 2 {
					t.Fatalf("%s entries = %d, want 2: %+v", tc.domain, len(res.Entries), res.Entries)
				}
				if res.Entries[0].Revision != "1" || res.Entries[0].Status != planning.EnvelopeStatusActive ||
					res.Entries[0].ActorEntityID != "ren" || res.Entries[0].SourceDocID != tc.docID || res.Entries[0].ProposalID != "prop-c11-1" ||
					res.Entries[1].Revision != "2" || res.Entries[1].Status != planning.EnvelopeStatusTombstoned ||
					res.Entries[1].ActorEntityID != "ren" || res.Entries[1].SourceDocID != tc.docID || res.Entries[1].ProposalID != "prop-c11-2" {
					t.Fatalf("unexpected %s entries: %+v", tc.domain, res.Entries)
				}
			}

			// 2. Verify unfiltered, conjunctive filters, limit=1 cursor pagination, and zero sentinel/payload leakage.
			unfiltered, err := h.AuditLog(ctx, planning.AuditLogRequest{Limit: 50})
			if err != nil {
				t.Fatalf("AuditLog(unfiltered): %v", err)
			}
			if len(unfiltered.Entries) != 4 || len(unfiltered.CoveredDomains) != 31 {
				t.Fatalf("unfiltered = (%d entries, %d domains), want (4, 31)", len(unfiltered.Entries), len(unfiltered.CoveredDomains))
			}
			byProp, err := h.AuditLog(ctx, planning.AuditLogRequest{
				ActorEntityID: "ren",
				ProposalID:    "prop-c11-1",
			})
			if err != nil {
				t.Fatalf("AuditLog(conjunctive): %v", err)
			}
			if len(byProp.Entries) != 2 {
				t.Fatalf("conjunctive filter entries = %d, want 2: %+v", len(byProp.Entries), byProp.Entries)
			}

			var paged []planning.AuditLogEntry
			cursor := ""
			for step := 0; step < 10; step++ {
				page, err := h.AuditLog(ctx, planning.AuditLogRequest{Limit: 1, After: cursor})
				if err != nil {
					t.Fatalf("AuditLog(page %d): %v", step, err)
				}
				paged = append(paged, page.Entries...)
				if page.NextCursor == "" {
					break
				}
				cursor = page.NextCursor
			}
			if !reflect.DeepEqual(paged, unfiltered.Entries) {
				t.Fatalf("limit=1 pagination mismatch:\ngot:  %+v\nwant: %+v", paged, unfiltered.Entries)
			}

			wire, err := json.Marshal(unfiltered)
			if err != nil {
				t.Fatal(err)
			}
			for _, forbidden := range []string{"SECRET_TAX_POS_NOTE", "SECRET_K1_NOTE", "file:///private/tax2026.pdf", "payload"} {
				if strings.Contains(string(wire), forbidden) {
					t.Fatalf("AuditLog(C11) leaked forbidden string %q: %s", forbidden, wire)
				}
			}

			// 3. Wrong keyParts count fails closed with ErrInvalidInput at /targetRef/keyParts.
			for _, dom := range []string{"tax-year-position", "private-business-k1"} {
				_, err = h.AuditLog(ctx, planning.AuditLogRequest{
					TargetRef: &planning.AuditLogTargetRef{Domain: dom, KeyParts: []string{"2026", "extra"}},
				})
				assertAuditInvalidPointer(t, err, "/targetRef/keyParts")
			}

			// 4. Future schemaVersion > 1 in each C11 revision collection fails closed with zero partial results.
			for _, tc := range []struct {
				revCol string
				key    string
			}{
				{"v1/taxyearpositionrev", "2027"},
				{"v1/privatebusinessk1rev", "k1-future"},
			} {
				hFut, stFut, _ := openAuditLogTestHousehold(t, backend)
				futureEnv := `{"schemaVersion":2,"revision":"1","status":"active","effectiveAt":"2026-07-03","recordedAt":"2026-07-03T10:00:00Z","payload":{}}`
				recBytes, err := json.Marshal(storage.RevisionRecord{Revision: 1, Envelope: futureEnv})
				if err != nil {
					t.Fatal(err)
				}
				if err := stFut.Update(ctx, func(tx household.Writer) error {
					return tx.Put(household.Key{
						Collection: tc.revCol,
						Parts:      []string{tc.key, storage.FormatRevisionKey(1)},
					}, recBytes)
				}); err != nil {
					t.Fatal(err)
				}
				failRes, failErr := hFut.AuditLog(ctx, planning.AuditLogRequest{})
				if !errors.Is(failErr, planning.ErrUnsupportedSchemaVersion) || len(failRes.Entries) != 0 {
					t.Fatalf("expected fail-closed ErrUnsupportedSchemaVersion on future schemaVersion in %s, got res=%+v err=%v", tc.revCol, failRes, failErr)
				}
			}
		})
	}
}

func TestAuditLogC11EvidenceDomains(t *testing.T) {
	ctx := t.Context()

	for _, backend := range []string{"memory", "sqlite"} {
		t.Run(backend, func(t *testing.T) {
			h, st, _ := openAuditLogTestHousehold(t, backend)

			// Seed create (rev 1 active), update/verify (rev 2 active), and archive (rev 3 tombstoned)
			// in v1/evidencerefrev and v1/extractionintakerev with canary URI, advisor PII, and note strings.
			seedRawAuditRevision(t, st, planning.EvidenceRefRevisionCollection, []string{"ev-pol-1"}, 1,
				storage.EnvelopeStatusActive, "2026-07-01", "2026-07-01T10:00:00Z",
				"alex", "doc-deed-1", "prop-ev-1",
				json.RawMessage(`{"id":"ev-pol-1","targetRef":"policy:term-20y","fieldPath":"/coverageAmount","value":{"kind":"string","string":"CANARY_EXTRACTED_NOTE"},"uri":"file:///Users/alex/Private/SecretDeed.pdf","advisorEmail":"attorney@private.example","notes":"CANARY_EXTRACTED_NOTE"}`),
			)
			seedRawAuditRevision(t, st, planning.EvidenceRefRevisionCollection, []string{"ev-pol-1"}, 2,
				storage.EnvelopeStatusActive, "2026-07-02", "2026-07-02T10:00:00Z",
				"alex", "doc-deed-1", "prop-ev-2",
				json.RawMessage(`{"id":"ev-pol-1","targetRef":"policy:term-20y","fieldPath":"/coverageAmount","verificationStatus":"verified","notes":"CANARY_EXTRACTED_NOTE_V2"}`),
			)
			seedRawAuditRevision(t, st, planning.EvidenceRefRevisionCollection, []string{"ev-pol-1"}, 3,
				storage.EnvelopeStatusTombstoned, "2026-07-03", "2026-07-03T10:00:00Z",
				"alex", "doc-deed-1", "prop-ev-3",
				nil,
			)

			seedRawAuditRevision(t, st, planning.ExtractionIntakeRevisionCollection, []string{"intake-pol-1"}, 1,
				storage.EnvelopeStatusActive, "2026-07-01", "2026-07-01T11:00:00Z",
				"alex", "doc-pol-1", "prop-ev-1",
				json.RawMessage(`{"id":"intake-pol-1","documentRefId":"doc-pol-1","uri":"file:///Users/alex/Private/SecretDeed.pdf","contact":"attorney@private.example","notes":"CANARY_EXTRACTED_NOTE"}`),
			)
			seedRawAuditRevision(t, st, planning.ExtractionIntakeRevisionCollection, []string{"intake-pol-1"}, 2,
				storage.EnvelopeStatusActive, "2026-07-02", "2026-07-02T11:00:00Z",
				"alex", "doc-pol-1", "prop-ev-2",
				json.RawMessage(`{"id":"intake-pol-1","documentRefId":"doc-pol-1","completeness":"complete","notes":"CANARY_EXTRACTED_NOTE_V2"}`),
			)
			seedRawAuditRevision(t, st, planning.ExtractionIntakeRevisionCollection, []string{"intake-pol-1"}, 3,
				storage.EnvelopeStatusTombstoned, "2026-07-03", "2026-07-03T11:00:00Z",
				"alex", "doc-pol-1", "prop-ev-3",
				nil,
			)

			// 1. Verify 28 sorted coveredDomains with canonical ASCII ordering and per-domain TargetRef queries.
			for _, tc := range []struct {
				domain string
				key    string
				docID  string
			}{
				{"evidence-ref", "ev-pol-1", "doc-deed-1"},
				{"extraction-intake", "intake-pol-1", "doc-pol-1"},
			} {
				res, err := h.AuditLog(ctx, planning.AuditLogRequest{
					TargetRef: &planning.AuditLogTargetRef{Domain: tc.domain, KeyParts: []string{tc.key}},
				})
				if err != nil {
					t.Fatalf("AuditLog(%s): %v", tc.domain, err)
				}
				if len(res.CoveredDomains) != 31 || !slices.IsSorted(res.CoveredDomains) || !slices.Contains(res.CoveredDomains, tc.domain) {
					t.Fatalf("unexpected coveredDomains for %s: %v", tc.domain, res.CoveredDomains)
				}
				idxEstate := slices.Index(res.CoveredDomains, "estate-instrument")
				idxEv := slices.Index(res.CoveredDomains, "evidence-ref")
				idxExc := slices.Index(res.CoveredDomains, "exception-state")
				idxExt := slices.Index(res.CoveredDomains, "extraction-intake")
				idxCur := slices.Index(res.CoveredDomains, "household-currency-record")
				if !(idxEstate < idxEv && idxEv < idxExc && idxExc < idxExt && idxExt < idxCur) {
					t.Fatalf("unexpected ASCII order in coveredDomains: %v", res.CoveredDomains)
				}
				if len(res.Entries) != 3 {
					t.Fatalf("%s entries = %d, want 3: %+v", tc.domain, len(res.Entries), res.Entries)
				}
				if res.Entries[0].Revision != "1" || res.Entries[0].Status != planning.EnvelopeStatusActive ||
					res.Entries[0].ActorEntityID != "alex" || res.Entries[0].SourceDocID != tc.docID || res.Entries[0].ProposalID != "prop-ev-1" ||
					res.Entries[1].Revision != "2" || res.Entries[1].Status != planning.EnvelopeStatusActive ||
					res.Entries[1].ActorEntityID != "alex" || res.Entries[1].SourceDocID != tc.docID || res.Entries[1].ProposalID != "prop-ev-2" ||
					res.Entries[2].Revision != "3" || res.Entries[2].Status != planning.EnvelopeStatusTombstoned ||
					res.Entries[2].ActorEntityID != "alex" || res.Entries[2].SourceDocID != tc.docID || res.Entries[2].ProposalID != "prop-ev-3" {
					t.Fatalf("unexpected %s entries: %+v", tc.domain, res.Entries)
				}
			}

			// 2. Verify unfiltered, actor/source/proposal/time-bound filters, limit=1 cursor pagination, and zero canary leakage.
			unfiltered, err := h.AuditLog(ctx, planning.AuditLogRequest{Limit: 50})
			if err != nil {
				t.Fatalf("AuditLog(unfiltered): %v", err)
			}
			if len(unfiltered.Entries) != 6 || len(unfiltered.CoveredDomains) != 31 {
				t.Fatalf("unfiltered = (%d entries, %d domains), want (6, 31)", len(unfiltered.Entries), len(unfiltered.CoveredDomains))
			}
			byFilter, err := h.AuditLog(ctx, planning.AuditLogRequest{
				ActorEntityID: "alex",
				SourceDocID:   "doc-deed-1",
				ProposalID:    "prop-ev-2",
				RecordedFrom:  "2026-07-02T00:00:00Z",
				RecordedUntil: "2026-07-03T00:00:00Z",
			})
			if err != nil {
				t.Fatalf("AuditLog(conjunctive): %v", err)
			}
			if len(byFilter.Entries) != 1 || byFilter.Entries[0].TargetRef.Domain != "evidence-ref" || byFilter.Entries[0].Revision != "2" {
				t.Fatalf("conjunctive filter entries = %+v, want only evidence-ref rev 2", byFilter.Entries)
			}

			var paged []planning.AuditLogEntry
			cursor := ""
			for step := 0; step < 10; step++ {
				page, err := h.AuditLog(ctx, planning.AuditLogRequest{Limit: 1, After: cursor})
				if err != nil {
					t.Fatalf("AuditLog(page %d): %v", step, err)
				}
				paged = append(paged, page.Entries...)
				if page.NextCursor == "" {
					break
				}
				cursor = page.NextCursor
			}
			if !reflect.DeepEqual(paged, unfiltered.Entries) {
				t.Fatalf("limit=1 pagination mismatch:\ngot:  %+v\nwant: %+v", paged, unfiltered.Entries)
			}

			wire, err := json.Marshal(unfiltered)
			if err != nil {
				t.Fatal(err)
			}
			for _, forbidden := range []string{
				"file:///Users/alex/Private/SecretDeed.pdf",
				"attorney@private.example",
				"CANARY_EXTRACTED_NOTE",
				"payload",
			} {
				if strings.Contains(string(wire), forbidden) {
					t.Fatalf("AuditLog(C11 evidence) leaked forbidden string %q: %s", forbidden, wire)
				}
			}

			// 3. Wrong keyParts count fails closed with ErrInvalidInput at /targetRef/keyParts.
			for _, dom := range []string{"evidence-ref", "extraction-intake"} {
				_, err = h.AuditLog(ctx, planning.AuditLogRequest{
					TargetRef: &planning.AuditLogTargetRef{Domain: dom, KeyParts: []string{"id-1", "extra"}},
				})
				assertAuditInvalidPointer(t, err, "/targetRef/keyParts")
			}

			// 4. Future schemaVersion > 1 in each C11 revision collection fails closed with zero partial results.
			for _, tc := range []struct {
				revCol    string
				key       string
				schemaVer int
			}{
				{planning.EvidenceRefRevisionCollection, "ev-future", planning.EvidenceRefSchemaVersion + 1},
				{planning.ExtractionIntakeRevisionCollection, "intake-future", planning.ExtractionIntakeSchemaVersion + 1},
			} {
				hFut, stFut, _ := openAuditLogTestHousehold(t, backend)
				futureEnv := fmt.Sprintf(`{"schemaVersion":%d,"revision":"1","status":"active","effectiveAt":"2026-07-04","recordedAt":"2026-07-04T10:00:00Z","payload":{}}`, tc.schemaVer)
				recBytes, err := json.Marshal(storage.RevisionRecord{Revision: 1, Envelope: futureEnv})
				if err != nil {
					t.Fatal(err)
				}
				if err := stFut.Update(ctx, func(tx household.Writer) error {
					return tx.Put(household.Key{
						Collection: tc.revCol,
						Parts:      []string{tc.key, storage.FormatRevisionKey(1)},
					}, recBytes)
				}); err != nil {
					t.Fatal(err)
				}
				failRes, failErr := hFut.AuditLog(ctx, planning.AuditLogRequest{})
				if !errors.Is(failErr, planning.ErrUnsupportedSchemaVersion) || len(failRes.Entries) != 0 {
					t.Fatalf("expected fail-closed ErrUnsupportedSchemaVersion on future schemaVersion in %s, got res=%+v err=%v", tc.revCol, failRes, failErr)
				}
			}
		})
	}
}
