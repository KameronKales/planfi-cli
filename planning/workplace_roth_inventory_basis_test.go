package planning_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/planning"
)

func TestObservedWorkplaceRothBasisAndReceipt(t *testing.T) {
	ctx := t.Context()
	usd := planning.USDFromCents
	h, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	p := workplaceRothPlan(t)
	a := &p.HouseholdBenefits.Accounts[0]
	a.Events = nil
	a.DesignatedRoth.OpeningBasis = new(usd(800000))
	if _, err := h.CreateScenario(ctx, "basis", p); err != nil {
		t.Fatal(err)
	}
	statement := planning.InvestmentAccount{
		ID: a.ID, Name: "Workplace plan", Owners: []string{a.OwnerID}, Employer: *a.Employer,
		Kind: "401k", Institution: "Example Custodian", AsOf: "2025-12-31",
		Balance: planning.KnownBalance(usd(1000000)), DesignatedRothBalance: new(usd(700000)),
		DesignatedRothBasis: new(usd(900017)),
	}
	q := planning.InventoryForecastRequest{Scenario: "basis", AccountIDs: []string{a.ID}, Months: 1}
	var revision planning.Revision
	for _, tc := range []struct {
		name      string
		basis     *planning.USD
		effective planning.USD
	}{
		{"loss", new(usd(900017)), usd(900017)},
		{"confirmed zero", new(usd(0)), usd(0)},
		{"independent scenario basis", nil, usd(800000)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			statement.DesignatedRothBasis = tc.basis
			detail, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{Account: statement, Revision: revision})
			if err != nil {
				t.Fatal(err)
			}
			revision = detail.Revision
			if q.ExpectedSourceVersion != nil {
				if _, err := h.ForecastWithAccountsReceipt(ctx, q); !errors.Is(err, planning.ErrRevisionConflict) {
					t.Fatalf("changed statement must invalidate the prior preview: %v", err)
				}
			}
			q.ExpectedSourceVersion = nil
			preview, err := h.ForecastWithAccounts(ctx, q)
			if err != nil {
				t.Fatal(err)
			}
			source := preview.Sources[0]
			if source.DesignatedRothBasis == nil != (tc.basis == nil) || tc.basis != nil && *source.DesignatedRothBasis != *tc.basis {
				t.Fatalf("basis recorded on the effective statement: %+v", source)
			}
			open := preview.Rows[0].Benefits.Accounts[0]
			if open.Balance != usd(1000000) || open.DesignatedRoth.RemainingBasis == nil || *open.DesignatedRoth.RemainingBasis != tc.effective {
				t.Fatalf("opening statement and effective tax basis: %+v, %+v", open, open.DesignatedRoth)
			}
			q.ExpectedSourceVersion = &preview.SourceVersion
			receipt, err := h.ForecastWithAccountsReceipt(ctx, q)
			if err != nil {
				t.Fatal(err)
			}
			rows, err := planning.ReplayForecast(ctx, receipt)
			if err != nil || !rows[1].Equal(preview.Rows[1]) {
				t.Fatalf("frozen basis replay: %v", err)
			}
		})
	}
	statement.DesignatedRothBasis = new(usd(-1))
	if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{Account: statement, Revision: revision}); err == nil || !errors.Is(err, planning.ErrInvalidInput) || !strings.Contains(err.Error(), "basis") {
		t.Fatalf("negative basis: %v", err)
	}
	statement.DesignatedRothBasis = new(usd(0))
	statement.DesignatedRothBalance = nil
	if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{Account: statement, Revision: revision}); err == nil || !errors.Is(err, planning.ErrInvalidInput) || !strings.Contains(err.Error(), "basis") {
		t.Fatalf("basis with an unknown Roth market value: %v", err)
	}
}
