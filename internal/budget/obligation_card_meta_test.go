package budget_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/internal/budget"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

func boolPtr(v bool) *bool { return &v }

func assertBudgetInvalidPointer(t *testing.T, err error, wantPtr string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected ErrInvalidInput at %s, got nil", wantPtr)
	}
	if !errors.Is(err, contractjson.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput at %s, got %T: %v", wantPtr, err, err)
	}
	gotPtr, ok := contractjson.Pointer(err)
	if !ok || gotPtr != wantPtr {
		t.Fatalf("pointer = %q (ok=%v), want %q (err=%v)", gotPtr, ok, wantPtr, err)
	}
}

func TestObligationMetaLegacyJSONAndValidation(t *testing.T) {
	ctx := t.Context()

	// Legacy v1/budget Entry JSON payload without obligationMeta deserializes with
	// ObligationMeta == nil and omits obligationMeta when re-marshaled.
	legacyEntryJSON := `{"id":"electric","name":"Electric","kind":"expense","amount_cents":14999,"frequency":"monthly","start_date":"2026-05-05"}`
	var decoded budget.Entry
	if err := json.Unmarshal([]byte(legacyEntryJSON), &decoded); err != nil {
		t.Fatalf("unmarshal legacy Entry: %v", err)
	}
	if decoded.ObligationMeta != nil {
		t.Fatalf("expected nil ObligationMeta on legacy payload, got %+v", decoded.ObligationMeta)
	}
	reencoded, err := json.Marshal(decoded)
	if err != nil {
		t.Fatalf("marshal legacy Entry: %v", err)
	}
	if strings.Contains(string(reencoded), "obligationMeta") {
		t.Fatalf("expected omitempty on nil ObligationMeta, got %s", string(reencoded))
	}

	// Valid recurring frequencies accept ObligationMeta, trim provider, and preserve explicit autopay=false.
	st := memory.New()
	if err := st.Update(ctx, func(tx storage.Writer) error {
		_, err := budget.SaveCard(ctx, tx, budget.SavedCard{
			Card: budget.Card{ID: "everyday", Name: "Everyday", CloseDay: 26, DueDay: 20},
		})
		return err
	}); err != nil {
		t.Fatalf("SaveCard: %v", err)
	}

	for _, tc := range []struct {
		id               string
		freq             string
		cardID           string
		paymentMethodRef string
		autopay          *bool
	}{
		{"util-weekly", "weekly", "", "account:checking.main_01", boolPtr(true)},
		{"util-monthly", "monthly", "everyday", "card:everyday", boolPtr(false)},
		{"util-quarterly", "quarterly", "", "card:everyday", nil},
		{"util-annual", "annual", "", "account:savings-01", boolPtr(true)},
	} {
		entry := budget.Entry{
			ID:        tc.id,
			Name:      "Utility " + tc.freq,
			Kind:      "expense",
			Frequency: tc.freq,
			Start:     "2026-05-05",
			Amount:    12500,
			CardID:    tc.cardID,
			ObligationMeta: &budget.RecurringObligationMeta{
				LinkedPropertyID:   "main.home_1",
				Provider:           "  Austin Energy  ",
				AccountNumberLast4: "0429",
				Autopay:            tc.autopay,
				PaymentMethodRef:   tc.paymentMethodRef,
				PortalURL:          "https://billing.example.com:8443/pay?acct=1#top",
				Notes:              "Meter #42\n\tEast fence gate",
			},
		}
		if err := st.Update(ctx, func(tx storage.Writer) error {
			_, err := budget.WriteEntry(ctx, tx, entry, "")
			return err
		}); err != nil {
			t.Fatalf("WriteEntry %s: %v", tc.id, err)
		}
	}

	var plan budget.Plan
	if err := st.View(ctx, func(tx storage.Reader) error {
		var err error
		plan, err = budget.Records(ctx, tx)
		return err
	}); err != nil {
		t.Fatalf("Records: %v", err)
	}
	if len(plan.Entries) != 4 {
		t.Fatalf("expected 4 entries, got %d", len(plan.Entries))
	}
	for _, e := range plan.Entries {
		if e.ObligationMeta == nil {
			t.Fatalf("entry %s lost ObligationMeta", e.ID)
		}
		if e.ObligationMeta.Provider != "Austin Energy" {
			t.Fatalf("entry %s provider = %q, want trimmed %q", e.ID, e.ObligationMeta.Provider, "Austin Energy")
		}
		if e.ID == "util-monthly" {
			if e.ObligationMeta.Autopay == nil || *e.ObligationMeta.Autopay != false {
				t.Fatalf("expected explicit autopay=false on util-monthly, got %v", e.ObligationMeta.Autopay)
			}
			raw, err := json.Marshal(e.Entry)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(raw), `"autopay":false`) {
				t.Fatalf("expected explicit autopay:false in JSON, got %s", string(raw))
			}
		}
		if e.ID == "util-quarterly" {
			if e.ObligationMeta.Autopay != nil {
				t.Fatalf("expected nil autopay on util-quarterly, got %v", *e.ObligationMeta.Autopay)
			}
		}
	}

	// Boundary checks: exact 120-byte provider (30 x 4-byte runes), 2048-byte URL, 1024-byte notes.
	maxEntry := budget.Entry{
		ID: "max-bounds", Name: "Max Bounds", Kind: "expense", Frequency: "monthly", Start: "2026-05-01", Amount: 1000,
		ObligationMeta: &budget.RecurringObligationMeta{
			Provider:  strings.Repeat("\U0001F3E0", 30), // 120 UTF-8 bytes
			PortalURL: "https://example.com/" + strings.Repeat("a", 2048-len("https://example.com/")),
			Notes:     "Line 1\n\t" + strings.Repeat("b", 1024-8),
		},
	}
	if err := maxEntry.Validate(); err != nil {
		t.Fatalf("expected exact upper-bound ObligationMeta to validate: %v", err)
	}

	// Negative validation cases at exact JSON Pointers.
	baseRecurring := func(m *budget.RecurringObligationMeta) budget.Entry {
		return budget.Entry{
			ID: "neg-bill", Name: "Neg Bill", Kind: "expense", Frequency: "monthly",
			Start: "2026-05-01", Amount: 5000, ObligationMeta: m,
		}
	}
	for _, tc := range []struct {
		name    string
		entry   budget.Entry
		pointer string
	}{
		{
			name: "rejected on income entry",
			entry: budget.Entry{
				ID: "pay", Name: "Pay", Kind: "income", Frequency: "monthly", Start: "2026-05-01", Amount: 500000,
				ObligationMeta: &budget.RecurringObligationMeta{Provider: "Employer"},
			},
			pointer: "/obligationMeta",
		},
		{
			name: "rejected on once expense",
			entry: budget.Entry{
				ID: "one-off", Name: "One Off", Kind: "expense", Frequency: "once", Start: "2026-05-01", Amount: 5000,
				ObligationMeta: &budget.RecurringObligationMeta{Provider: "Plumber"},
			},
			pointer: "/obligationMeta",
		},
		{
			name:    "rejected empty non-nil object",
			entry:   baseRecurring(&budget.RecurringObligationMeta{}),
			pointer: "/obligationMeta",
		},
		{
			name:    "invalid linkedPropertyId uppercase",
			entry:   baseRecurring(&budget.RecurringObligationMeta{LinkedPropertyID: "MainHome"}),
			pointer: "/obligationMeta/linkedPropertyId",
		},
		{
			name:    "invalid linkedPropertyId too long",
			entry:   baseRecurring(&budget.RecurringObligationMeta{LinkedPropertyID: strings.Repeat("a", 65)}),
			pointer: "/obligationMeta/linkedPropertyId",
		},
		{
			name:    "provider blank whitespace",
			entry:   baseRecurring(&budget.RecurringObligationMeta{Provider: "   "}),
			pointer: "/obligationMeta/provider",
		},
		{
			name:    "provider exceeds 120 UTF-8 bytes",
			entry:   baseRecurring(&budget.RecurringObligationMeta{Provider: strings.Repeat("x", 121)}),
			pointer: "/obligationMeta/provider",
		},
		{
			name:    "provider multibyte exceeds 120 UTF-8 bytes",
			entry:   baseRecurring(&budget.RecurringObligationMeta{Provider: strings.Repeat("\U0001F3E0", 31)}),
			pointer: "/obligationMeta/provider",
		},
		{
			name:    "provider control char",
			entry:   baseRecurring(&budget.RecurringObligationMeta{Provider: "Austin\nEnergy"}),
			pointer: "/obligationMeta/provider",
		},
		{
			name:    "provider invalid UTF-8",
			entry:   baseRecurring(&budget.RecurringObligationMeta{Provider: string([]byte{0xff, 0xfe})}),
			pointer: "/obligationMeta/provider",
		},
		{
			name:    "accountNumberLast4 3 digits",
			entry:   baseRecurring(&budget.RecurringObligationMeta{AccountNumberLast4: "123"}),
			pointer: "/obligationMeta/accountNumberLast4",
		},
		{
			name:    "accountNumberLast4 5 digits",
			entry:   baseRecurring(&budget.RecurringObligationMeta{AccountNumberLast4: "12345"}),
			pointer: "/obligationMeta/accountNumberLast4",
		},
		{
			name:    "accountNumberLast4 non-digit",
			entry:   baseRecurring(&budget.RecurringObligationMeta{AccountNumberLast4: "12a4"}),
			pointer: "/obligationMeta/accountNumberLast4",
		},
		{
			name:    "paymentMethodRef bad prefix",
			entry:   baseRecurring(&budget.RecurringObligationMeta{PaymentMethodRef: "bank:checking"}),
			pointer: "/obligationMeta/paymentMethodRef",
		},
		{
			name: "paymentMethodRef card mismatch with CardID",
			entry: budget.Entry{
				ID: "mismatch", Name: "Mismatch", Kind: "expense", Frequency: "monthly", Start: "2026-05-01", Amount: 5000,
				CardID:         "everyday",
				ObligationMeta: &budget.RecurringObligationMeta{PaymentMethodRef: "card:other"},
			},
			pointer: "/obligationMeta/paymentMethodRef",
		},
		{
			name: "paymentMethodRef account contradicts CardID",
			entry: budget.Entry{
				ID: "contradict", Name: "Contradict", Kind: "expense", Frequency: "monthly", Start: "2026-05-01", Amount: 5000,
				CardID:         "everyday",
				ObligationMeta: &budget.RecurringObligationMeta{PaymentMethodRef: "account:checking"},
			},
			pointer: "/obligationMeta/paymentMethodRef",
		},
		{
			name:    "portalUrl http scheme rejected",
			entry:   baseRecurring(&budget.RecurringObligationMeta{PortalURL: "http://example.com/pay"}),
			pointer: "/obligationMeta/portalUrl",
		},
		{
			name:    "portalUrl uppercase HTTPS scheme rejected",
			entry:   baseRecurring(&budget.RecurringObligationMeta{PortalURL: "HTTPS://example.com/pay"}),
			pointer: "/obligationMeta/portalUrl",
		},
		{
			name:    "portalUrl javascript scheme rejected",
			entry:   baseRecurring(&budget.RecurringObligationMeta{PortalURL: "javascript:alert(1)"}),
			pointer: "/obligationMeta/portalUrl",
		},
		{
			name:    "portalUrl data scheme rejected",
			entry:   baseRecurring(&budget.RecurringObligationMeta{PortalURL: "data:text/html,hi"}),
			pointer: "/obligationMeta/portalUrl",
		},
		{
			name:    "portalUrl file scheme rejected",
			entry:   baseRecurring(&budget.RecurringObligationMeta{PortalURL: "file:///etc/passwd"}),
			pointer: "/obligationMeta/portalUrl",
		},
		{
			name:    "portalUrl relative URL rejected",
			entry:   baseRecurring(&budget.RecurringObligationMeta{PortalURL: "/billing/pay"}),
			pointer: "/obligationMeta/portalUrl",
		},
		{
			name:    "portalUrl embedded user:pass rejected",
			entry:   baseRecurring(&budget.RecurringObligationMeta{PortalURL: "https://u:p@example.com/pay"}),
			pointer: "/obligationMeta/portalUrl",
		},
		{
			name:    "portalUrl embedded user rejected",
			entry:   baseRecurring(&budget.RecurringObligationMeta{PortalURL: "https://user@example.com/pay"}),
			pointer: "/obligationMeta/portalUrl",
		},
		{
			name:    "portalUrl empty host rejected",
			entry:   baseRecurring(&budget.RecurringObligationMeta{PortalURL: "https:///pay"}),
			pointer: "/obligationMeta/portalUrl",
		},
		{
			name:    "portalUrl whitespace rejected",
			entry:   baseRecurring(&budget.RecurringObligationMeta{PortalURL: "https://example.com/my pay"}),
			pointer: "/obligationMeta/portalUrl",
		},
		{
			name:    "portalUrl exceeds 2048 bytes",
			entry:   baseRecurring(&budget.RecurringObligationMeta{PortalURL: "https://example.com/" + strings.Repeat("a", 2049-len("https://example.com/"))}),
			pointer: "/obligationMeta/portalUrl",
		},
		{
			name:    "notes exceeds 1024 UTF-8 bytes",
			entry:   baseRecurring(&budget.RecurringObligationMeta{Notes: strings.Repeat("n", 1025)}),
			pointer: "/obligationMeta/notes",
		},
		{
			name:    "notes forbids carriage return",
			entry:   baseRecurring(&budget.RecurringObligationMeta{Notes: "line1\r\nline2"}),
			pointer: "/obligationMeta/notes",
		},
		{
			name:    "notes forbids NUL byte",
			entry:   baseRecurring(&budget.RecurringObligationMeta{Notes: "null\x00byte"}),
			pointer: "/obligationMeta/notes",
		},
		{
			name:    "notes invalid UTF-8",
			entry:   baseRecurring(&budget.RecurringObligationMeta{Notes: string([]byte{0xff})}),
			pointer: "/obligationMeta/notes",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := st.Update(ctx, func(tx storage.Writer) error {
				_, err := budget.WriteEntry(ctx, tx, tc.entry, "")
				return err
			})
			assertBudgetInvalidPointer(t, err, tc.pointer)
		})
	}

	// Missing card:<id> in paymentMethodRef fails in tx with exact pointer and zero mutation.
	err = st.Update(ctx, func(tx storage.Writer) error {
		_, err := budget.WriteEntry(ctx, tx, baseRecurring(&budget.RecurringObligationMeta{
			PaymentMethodRef: "card:missing-card",
		}), "")
		return err
	})
	assertBudgetInvalidPointer(t, err, "/obligationMeta/paymentMethodRef")

	var after budget.Plan
	if err := st.View(ctx, func(tx storage.Reader) error {
		var err error
		after, err = budget.Records(ctx, tx)
		return err
	}); err != nil {
		t.Fatalf("Records after negatives: %v", err)
	}
	if len(after.Entries) != 4 {
		t.Fatalf("expected zero DB mutation on rejected writes, got %d entries", len(after.Entries))
	}
}

func TestCardMetadataLegacyJSONAndValidation(t *testing.T) {
	ctx := t.Context()

	// Legacy v1/budget Card JSON payload deserializes cleanly and omits new optional fields.
	legacyCardJSON := `{"id":"everyday","name":"Everyday","closing_day":26,"payment_day":20}`
	var decoded budget.Card
	if err := json.Unmarshal([]byte(legacyCardJSON), &decoded); err != nil {
		t.Fatalf("unmarshal legacy Card: %v", err)
	}
	if decoded.AutopayAccountID != "" || decoded.PrimaryHolderEntityRef != "" || decoded.AuthorizedUserEntityRefs != nil {
		t.Fatalf("expected empty metadata on legacy Card, got %+v", decoded)
	}
	reencoded, err := json.Marshal(decoded)
	if err != nil {
		t.Fatalf("marshal legacy Card: %v", err)
	}
	for _, field := range []string{"autopayAccountId", "primaryHolderEntityRef", "authorizedUserEntityRefs"} {
		if strings.Contains(string(reencoded), field) {
			t.Fatalf("expected omitempty for %s, got %s", field, string(reencoded))
		}
	}

	// Valid card metadata saves with canonical sorted AuthorizedUserEntityRefs.
	st := memory.New()
	var saved budget.SavedCard
	if err := st.Update(ctx, func(tx storage.Writer) error {
		var err error
		saved, err = budget.SaveCard(ctx, tx, budget.SavedCard{
			Card: budget.Card{
				ID:                       "travel",
				Name:                     "Travel Card",
				CloseDay:                 15,
				DueDay:                   10,
				AutopayAccountID:         "checking.joint_01",
				PrimaryHolderEntityRef:   "entity:alice",
				AuthorizedUserEntityRefs: []string{"entity:zoe", "entity:bob"},
			},
		})
		return err
	}); err != nil {
		t.Fatalf("SaveCard: %v", err)
	}
	if len(saved.AuthorizedUserEntityRefs) != 2 || saved.AuthorizedUserEntityRefs[0] != "entity:bob" || saved.AuthorizedUserEntityRefs[1] != "entity:zoe" {
		t.Fatalf("expected sorted authorizedUserEntityRefs, got %v", saved.AuthorizedUserEntityRefs)
	}

	// Negative Card metadata cases.
	tooMany := make([]string, 21)
	for i := range tooMany {
		tooMany[i] = fmt.Sprintf("entity:person-%02d", i)
	}
	for _, tc := range []struct {
		name    string
		card    budget.Card
		pointer string
	}{
		{
			name:    "invalid autopayAccountId",
			card:    budget.Card{ID: "bad", Name: "Bad", CloseDay: 15, DueDay: 10, AutopayAccountID: "Checking_Main"},
			pointer: "/autopayAccountId",
		},
		{
			name:    "invalid primaryHolderEntityRef prefix",
			card:    budget.Card{ID: "bad", Name: "Bad", CloseDay: 15, DueDay: 10, PrimaryHolderEntityRef: "property:home"},
			pointer: "/primaryHolderEntityRef",
		},
		{
			name:    "too many authorizedUserEntityRefs",
			card:    budget.Card{ID: "bad", Name: "Bad", CloseDay: 15, DueDay: 10, AuthorizedUserEntityRefs: tooMany},
			pointer: "/authorizedUserEntityRefs",
		},
		{
			name:    "duplicate authorizedUserEntityRef",
			card:    budget.Card{ID: "bad", Name: "Bad", CloseDay: 15, DueDay: 10, AuthorizedUserEntityRefs: []string{"entity:bob", "entity:bob"}},
			pointer: "/authorizedUserEntityRefs/1",
		},
		{
			name:    "primary duplicated inside authorizedUserEntityRefs",
			card:    budget.Card{ID: "bad", Name: "Bad", CloseDay: 15, DueDay: 10, PrimaryHolderEntityRef: "entity:alice", AuthorizedUserEntityRefs: []string{"entity:bob", "entity:alice"}},
			pointer: "/authorizedUserEntityRefs/1",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assertBudgetInvalidPointer(t, tc.card.Validate(), tc.pointer)
		})
	}
}
