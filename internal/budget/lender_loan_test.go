package budget_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/internal/budget"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

func TestLenderLoanMetadataJSONAndStorage(t *testing.T) {
	ctx := t.Context()

	// Legacy JSON payload without PropertyID / AutopayAccountID deserializes cleanly
	// and omits both fields when re-marshaled.
	legacyJSON := `{"ID":"home-mortgage","Date":"2021-03-01","Principal":40000000}`
	var decoded budget.LenderLoan
	if err := json.Unmarshal([]byte(legacyJSON), &decoded); err != nil {
		t.Fatalf("unmarshal legacy LenderLoan: %v", err)
	}
	if decoded.ID != "home-mortgage" || decoded.Date != "2021-03-01" || decoded.Principal != 40000000 {
		t.Fatalf("unexpected decoded legacy LenderLoan: %+v", decoded)
	}
	if decoded.PropertyID != "" || decoded.AutopayAccountID != "" {
		t.Fatalf("expected empty PropertyID/AutopayAccountID on legacy payload, got %+v", decoded)
	}
	reencoded, err := json.Marshal(decoded)
	if err != nil {
		t.Fatalf("marshal legacy LenderLoan: %v", err)
	}
	if strings.Contains(string(reencoded), "PropertyID") || strings.Contains(string(reencoded), "AutopayAccountID") {
		t.Fatalf("expected omitempty on empty metadata fields, got %s", string(reencoded))
	}

	// Saving, reading, updating metadata, and archiving preserves PropertyID and AutopayAccountID.
	st := memory.New()
	var rev1 string
	if err := st.Update(ctx, func(tx storage.Writer) error {
		var err error
		rev1, err = budget.SaveLenderLoan(ctx, tx, budget.LenderLoan{
			ID:               "home-mortgage",
			Date:             "2021-03-01",
			Principal:        40000000,
			PropertyID:       "home.oak_ave-1",
			AutopayAccountID: "checking.main_01",
		})
		return err
	}); err != nil {
		t.Fatalf("SaveLenderLoan: %v", err)
	}

	var plan budget.Plan
	if err := st.View(ctx, func(tx storage.Reader) error {
		var err error
		plan, err = budget.Records(ctx, tx)
		return err
	}); err != nil {
		t.Fatalf("Records: %v", err)
	}
	if len(plan.LenderLoans) != 1 {
		t.Fatalf("expected 1 lender loan, got %d", len(plan.LenderLoans))
	}
	got := plan.LenderLoans[0]
	if got.PropertyID != "home.oak_ave-1" || got.AutopayAccountID != "checking.main_01" || got.Revision != rev1 {
		t.Fatalf("saved loan metadata mismatch: %+v", got)
	}

	var archived budget.LenderLoan
	if err := st.Update(ctx, func(tx storage.Writer) error {
		var err error
		archived, err = budget.ArchiveLenderLoan(ctx, tx, "home-mortgage", rev1)
		return err
	}); err != nil {
		t.Fatalf("ArchiveLenderLoan: %v", err)
	}
	if !archived.Archived || archived.PropertyID != "home.oak_ave-1" || archived.AutopayAccountID != "checking.main_01" {
		t.Fatalf("archived loan lost metadata: %+v", archived)
	}
}
