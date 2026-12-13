package main

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/planning"
)

func TestBrokerageEquityHSARealEstateRevisionBoundariesCLI(t *testing.T) {
	ctx := t.Context()
	c := isolatedCLI(t)
	db := filepath.Join(t.TempDir(), "brokerage-domains-rev-boundary.sqlite")
	t.Setenv("PLANFI_DB", db)

	expectErr := func(op, body, wantCode, wantPointer string) {
		t.Helper()
		out, err := c.call(body, "--json", "ops", op)
		if err == nil {
			t.Fatalf("%s(%s): expected error %s, succeeded with %s", op, body, wantCode, out)
		}
		var env envelope
		if uErr := json.Unmarshal([]byte(out), &env); uErr != nil || env.OK || env.Error == nil {
			t.Fatalf("%s(%s): malformed error envelope %s (err=%v)", op, body, out, uErr)
		}
		if env.Error.Code != wantCode {
			t.Fatalf("%s(%s): code=%q, want %q (body=%s)", op, body, env.Error.Code, wantCode, out)
		}
		if wantPointer != "" && env.Error.Pointer != wantPointer {
			t.Fatalf("%s(%s): pointer=%q, want %q (body=%s)", op, body, env.Error.Pointer, wantPointer, out)
		}
	}

	rawField := func(raw json.RawMessage, key string) string {
		t.Helper()
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(raw, &obj); err != nil {
			t.Fatalf("unmarshal %s: %v", raw, err)
		}
		return string(obj[key])
	}

	// -------------------------------------------------------------------------
	// 1. save-investment-account & archive-investment-account
	// -------------------------------------------------------------------------
	acctJSON := func(id, bal, revFragment string) string {
		revPart := ""
		if revFragment != "" {
			revPart = revFragment + ","
		}
		return `{` + revPart + `"account":{"id":"` + id + `","name":"Boundary HSA ` + id + `","owners":["Alex"],"institution":"Cedar","kind":"hsa","openedOn":"2020-01-01","asOf":"2026-01-31","balance":{"status":"known","value":{"currency":"USD","amount":"` + bal + `"}}}}`
	}

	// Invalid revisions rejected at /revision before any write.
	for _, badRev := range []string{`"revision":"0"`, `"revision":-1`, `"revision":1.5`, `"revision":true`, `"revision":null`} {
		expectErr("save-investment-account", acctJSON("acct-main", "12345.67", badRev), "invalid_input", "/revision")
	}
	// Editing a nonexistent account fails with revision_conflict.
	expectErr("save-investment-account", acctJSON("acct-main", "12345.67", `"revision":"1"`), "revision_conflict", "")

	// Create via omitted revision, empty "", and legacy JSON 0 all succeed with canonical string "1".
	createdMain := operationResult(t, c, acctJSON("acct-main", "12345.67", ""), "ops", "save-investment-account")
	if got := rawField(createdMain, "revision"); got != `"1"` {
		t.Fatalf("save-investment-account(omitted) revision = %s, want \"1\" (full=%s)", got, createdMain)
	}
	createdEmpty := operationResult(t, c, acctJSON("acct-empty", "100.01", `"revision":""`), "ops", "save-investment-account")
	if got := rawField(createdEmpty, "revision"); got != `"1"` {
		t.Fatalf("save-investment-account(\"\") revision = %s, want \"1\"", got)
	}
	createdLegacyZero := operationResult(t, c, acctJSON("acct-zero", "200.02", `"revision":0`), "ops", "save-investment-account")
	if got := rawField(createdLegacyZero, "revision"); got != `"1"` {
		t.Fatalf("save-investment-account(0) revision = %s, want \"1\"", got)
	}

	// Duplicate create (omitted, "", legacy 0) fails with revision_conflict.
	for _, dupRev := range []string{"", `"revision":""`, `"revision":0`} {
		expectErr("save-investment-account", acctJSON("acct-main", "99999.99", dupRev), "revision_conflict", "")
	}

	// Edit with canonical string "1" -> "2", then reject stale/opaque tokens, then edit with legacy integer 2 -> "3".
	editedAcct2 := operationResult(t, c, acctJSON("acct-main", "12346.67", `"revision":"1"`), "ops", "save-investment-account")
	if got := rawField(editedAcct2, "revision"); got != `"2"` {
		t.Fatalf("save-investment-account(\"1\") revision = %s, want \"2\"", got)
	}
	for _, staleRev := range []string{`"revision":"1"`, `"revision":1`, `"revision":"02"`, `"revision":"bogus"`, `"revision":"99"`} {
		expectErr("save-investment-account", acctJSON("acct-main", "88888.88", staleRev), "revision_conflict", "")
	}
	editedAcct3 := operationResult(t, c, acctJSON("acct-main", "12347.67", `"revision":2`), "ops", "save-investment-account")
	if got := rawField(editedAcct3, "revision"); got != `"3"` {
		t.Fatalf("save-investment-account(legacy 2) revision = %s, want \"3\"", got)
	}

	// Verify household-state emits string accountRevisions and invest accounts show formats %s cleanly.
	stateRaw := operationResult(t, c, `{}`, "ops", "household-state")
	var stateObj map[string]json.RawMessage
	if err := json.Unmarshal(stateRaw, &stateObj); err != nil {
		t.Fatal(err)
	}
	if got := rawField(stateObj["accountRevisions"], "acct-main"); got != `"3"` {
		t.Fatalf("household-state accountRevisions.acct-main = %s, want \"3\"", got)
	}
	showOut := c.must("", "invest", "accounts", "show", "acct-main")
	if !strings.Contains(showOut, "Revision: 3\n") {
		t.Fatalf("invest accounts show missing clean 'Revision: 3':\n%s", showOut)
	}

	// Multi-digit revision ordering check ("10" > "2"): advance acct-empty through revision "10" on the same asOf date.
	for rev := int64(1); rev < 10; rev++ {
		bal := "100.0" + string(rune('1'+rev%9))
		if rev == 9 {
			bal = "777.77"
		}
		res := operationResult(t, c, acctJSON("acct-empty", bal, `"revision":"`+planning.RevisionFromInt64(rev).String()+`"`), "ops", "save-investment-account")
		want := `"` + planning.RevisionFromInt64(rev+1).String() + `"`
		if got := rawField(res, "revision"); got != want {
			t.Fatalf("revision %d->%d got %s, want %s", rev, rev+1, got, want)
		}
	}
	asOfRaw := operationResult(t, c, `{"asOf":"2026-01-31"}`, "ops", "list-investment-accounts")
	var asOfInv planning.InvestmentInventory
	if err := json.Unmarshal(asOfRaw, &asOfInv); err != nil {
		t.Fatal(err)
	}
	var foundRev10 *planning.InvestmentAccountDetail
	for i := range asOfInv.Accounts {
		if asOfInv.Accounts[i].Account.ID == "acct-empty" {
			foundRev10 = &asOfInv.Accounts[i]
		}
	}
	if foundRev10 == nil || foundRev10.Revision != "10" {
		t.Fatalf("valuationAsOf failed numeric revision ordering for rev 10: %+v", foundRev10)
	}
	if v, ok := foundRev10.Account.Balance.Value(); !ok || v.Cents() != 77777 {
		t.Fatalf("expected revision 10 balance $777.77, got %+v (%v)", v, ok)
	}

	// archive-investment-account rejects "", "0", legacy 0 as invalid_input at /revision, stale as revision_conflict, archives "1" -> "2".
	for _, bad := range []string{`{"id":"acct-zero","revision":""}`, `{"id":"acct-zero","revision":"0"}`, `{"id":"acct-zero","revision":0}`} {
		expectErr("archive-investment-account", bad, "invalid_input", "/revision")
	}
	expectErr("archive-investment-account", `{"id":"acct-zero","revision":"9"}`, "revision_conflict", "")
	archAcctRaw := operationResult(t, c, `{"id":"acct-zero","revision":"1"}`, "ops", "archive-investment-account")
	if got := rawField(archAcctRaw, "revision"); got != `"2"` {
		t.Fatalf("archive-investment-account revision = %s, want \"2\"", got)
	}

	// -------------------------------------------------------------------------
	// 2. save-equity-grant, archive-equity-grant & project-equity-comp
	// -------------------------------------------------------------------------
	grantJSON := func(id, employer, revFragment string) string {
		revPart := ""
		if revFragment != "" {
			revPart = revFragment + ","
		}
		return `{` + revPart + `"grant":{"id":"` + id + `","kind":"rsu","symbol":"ACME","owner":"Alex","employer":"` + employer + `","grantDate":"2025-02-15","totalShares":100,"vestingSchedule":[{"id":"t1","vestDate":"2026-02-15","shares":100}]}}`
	}

	for _, badRev := range []string{`"revision":"0"`, `"revision":-1`, `"revision":1.25`, `"revision":false`, `"revision":null`} {
		expectErr("save-equity-grant", grantJSON("rsu-b", "Acme", badRev), "invalid_input", "/revision")
	}
	expectErr("save-equity-grant", grantJSON("rsu-b", "Acme", `"revision":"1"`), "revision_conflict", "")

	g1 := operationResult(t, c, grantJSON("rsu-b", "Acme", ""), "ops", "save-equity-grant")
	if got := rawField(g1, "revision"); got != `"1"` {
		t.Fatalf("save-equity-grant(omitted) revision = %s, want \"1\"", got)
	}
	gEmpty := operationResult(t, c, grantJSON("rsu-empty", "Acme", `"revision":""`), "ops", "save-equity-grant")
	if got := rawField(gEmpty, "revision"); got != `"1"` {
		t.Fatalf("save-equity-grant(\"\") revision = %s, want \"1\"", got)
	}
	gZero := operationResult(t, c, grantJSON("rsu-zero", "Acme", `"revision":0`), "ops", "save-equity-grant")
	if got := rawField(gZero, "revision"); got != `"1"` {
		t.Fatalf("save-equity-grant(0) revision = %s, want \"1\"", got)
	}
	for _, dupRev := range []string{"", `"revision":""`, `"revision":0`} {
		expectErr("save-equity-grant", grantJSON("rsu-b", "Dup", dupRev), "revision_conflict", "")
	}
	g2 := operationResult(t, c, grantJSON("rsu-b", "Acme v2", `"revision":"1"`), "ops", "save-equity-grant")
	if got := rawField(g2, "revision"); got != `"2"` {
		t.Fatalf("save-equity-grant(\"1\") revision = %s, want \"2\"", got)
	}
	for _, staleRev := range []string{`"revision":"1"`, `"revision":1`, `"revision":"02"`, `"revision":"bogus"`} {
		expectErr("save-equity-grant", grantJSON("rsu-b", "Stale", staleRev), "revision_conflict", "")
	}
	g3 := operationResult(t, c, grantJSON("rsu-b", "Acme v3", `"revision":2`), "ops", "save-equity-grant")
	if got := rawField(g3, "revision"); got != `"3"` {
		t.Fatalf("save-equity-grant(legacy 2) revision = %s, want \"3\"", got)
	}
	projEquity := operationResult(t, c, `{"grantId":"rsu-b","taxContext":{"taxYear":2026,"filingStatus":"single","baselineOrdinaryTaxableIncome":{"currency":"USD","amount":"180000.00"}},"event":{"kind":"rsu_vest","trancheIds":["t1"],"vestFmv":{"currency":"USD","amount":"210.03"}}}`, "ops", "project-equity-comp")
	if got := rawField(projEquity, "grantRevision"); got != `"3"` {
		t.Fatalf("project-equity-comp grantRevision = %s, want \"3\" (full=%s)", got, projEquity)
	}
	for _, bad := range []string{`{"id":"rsu-b","revision":""}`, `{"id":"rsu-b","revision":"0"}`, `{"id":"rsu-b","revision":0}`} {
		expectErr("archive-equity-grant", bad, "invalid_input", "/revision")
	}
	expectErr("archive-equity-grant", `{"id":"rsu-b","revision":"2"}`, "revision_conflict", "")
	g4 := operationResult(t, c, `{"id":"rsu-b","revision":"3"}`, "ops", "archive-equity-grant")
	if got := rawField(g4, "revision"); got != `"4"` {
		t.Fatalf("archive-equity-grant revision = %s, want \"4\"", got)
	}

	// -------------------------------------------------------------------------
	// 3. save-hsa-receipt & archive-hsa-receipt
	// -------------------------------------------------------------------------
	hsaJSON := func(id, amt, revFragment string) string {
		revPart := ""
		if revFragment != "" {
			revPart = revFragment + ","
		}
		return `{` + revPart + `"receipt":{"id":"` + id + `","hsaAccountId":"acct-main","serviceDate":"2025-03-10","provider":"Boundary Clinic","amount":{"currency":"USD","amount":"` + amt + `"}}}`
	}

	for _, badRev := range []string{`"revision":"0"`, `"revision":-1`, `"revision":2.5`, `"revision":true`, `"revision":null`} {
		expectErr("save-hsa-receipt", hsaJSON("rx-b", "425.55", badRev), "invalid_input", "/revision")
	}
	expectErr("save-hsa-receipt", hsaJSON("rx-b", "425.55", `"revision":"1"`), "revision_conflict", "")

	rx1 := operationResult(t, c, hsaJSON("rx-b", "425.55", ""), "ops", "save-hsa-receipt")
	if got := rawField(rx1, "revision"); got != `"1"` {
		t.Fatalf("save-hsa-receipt(omitted) revision = %s, want \"1\"", got)
	}
	rxEmpty := operationResult(t, c, hsaJSON("rx-empty", "10.01", `"revision":""`), "ops", "save-hsa-receipt")
	if got := rawField(rxEmpty, "revision"); got != `"1"` {
		t.Fatalf("save-hsa-receipt(\"\") revision = %s, want \"1\"", got)
	}
	rxZero := operationResult(t, c, hsaJSON("rx-zero", "20.02", `"revision":0`), "ops", "save-hsa-receipt")
	if got := rawField(rxZero, "revision"); got != `"1"` {
		t.Fatalf("save-hsa-receipt(0) revision = %s, want \"1\"", got)
	}
	for _, dupRev := range []string{"", `"revision":""`, `"revision":0`} {
		expectErr("save-hsa-receipt", hsaJSON("rx-b", "999.99", dupRev), "revision_conflict", "")
	}
	rx2 := operationResult(t, c, hsaJSON("rx-b", "426.55", `"revision":"1"`), "ops", "save-hsa-receipt")
	if got := rawField(rx2, "revision"); got != `"2"` {
		t.Fatalf("save-hsa-receipt(\"1\") revision = %s, want \"2\"", got)
	}
	for _, staleRev := range []string{`"revision":"1"`, `"revision":1`, `"revision":"02"`, `"revision":"bogus"`} {
		expectErr("save-hsa-receipt", hsaJSON("rx-b", "888.88", staleRev), "revision_conflict", "")
	}
	rx3 := operationResult(t, c, hsaJSON("rx-b", "427.55", `"revision":2`), "ops", "save-hsa-receipt")
	if got := rawField(rx3, "revision"); got != `"3"` {
		t.Fatalf("save-hsa-receipt(legacy 2) revision = %s, want \"3\"", got)
	}
	for _, bad := range []string{`{"id":"rx-b","revision":""}`, `{"id":"rx-b","revision":"0"}`, `{"id":"rx-b","revision":0}`} {
		expectErr("archive-hsa-receipt", bad, "invalid_input", "/revision")
	}
	expectErr("archive-hsa-receipt", `{"id":"rx-b","revision":"2"}`, "revision_conflict", "")
	rx4 := operationResult(t, c, `{"id":"rx-b","revision":"3"}`, "ops", "archive-hsa-receipt")
	if got := rawField(rx4, "revision"); got != `"4"` {
		t.Fatalf("archive-hsa-receipt revision = %s, want \"4\"", got)
	}

	// -------------------------------------------------------------------------
	// 4. save-real-estate-property, archive-real-estate-property & project-real-estate
	// -------------------------------------------------------------------------
	propJSON := func(id, name, revFragment string) string {
		revPart := ""
		if revFragment != "" {
			revPart = revFragment + ","
		}
		return `{` + revPart + `"property":{"id":"` + id + `","name":"` + name + `","kind":"primary_residence","owner":"Alex","purchaseDate":"2019-06-01","purchasePrice":{"currency":"USD","amount":"400000.07"},"closingCosts":{"currency":"USD","amount":"10000.00"},"primaryResidenceStartDate":"2019-06-01","primaryResidenceEndDate":"2026-06-15"}}`
	}

	for _, badRev := range []string{`"revision":"0"`, `"revision":-1`, `"revision":3.5`, `"revision":true`, `"revision":null`} {
		expectErr("save-real-estate-property", propJSON("prop-b", "Oak Home", badRev), "invalid_input", "/revision")
	}
	expectErr("save-real-estate-property", propJSON("prop-b", "Oak Home", `"revision":"1"`), "revision_conflict", "")

	p1 := operationResult(t, c, propJSON("prop-b", "Oak Home", ""), "ops", "save-real-estate-property")
	if got := rawField(p1, "revision"); got != `"1"` {
		t.Fatalf("save-real-estate-property(omitted) revision = %s, want \"1\"", got)
	}
	pEmpty := operationResult(t, c, propJSON("prop-empty", "Pine Home", `"revision":""`), "ops", "save-real-estate-property")
	if got := rawField(pEmpty, "revision"); got != `"1"` {
		t.Fatalf("save-real-estate-property(\"\") revision = %s, want \"1\"", got)
	}
	pZero := operationResult(t, c, propJSON("prop-zero", "Birch Home", `"revision":0`), "ops", "save-real-estate-property")
	if got := rawField(pZero, "revision"); got != `"1"` {
		t.Fatalf("save-real-estate-property(0) revision = %s, want \"1\"", got)
	}
	for _, dupRev := range []string{"", `"revision":""`, `"revision":0`} {
		expectErr("save-real-estate-property", propJSON("prop-b", "Dup", dupRev), "revision_conflict", "")
	}
	p2 := operationResult(t, c, propJSON("prop-b", "Oak Home v2", `"revision":"1"`), "ops", "save-real-estate-property")
	if got := rawField(p2, "revision"); got != `"2"` {
		t.Fatalf("save-real-estate-property(\"1\") revision = %s, want \"2\"", got)
	}
	for _, staleRev := range []string{`"revision":"1"`, `"revision":1`, `"revision":"02"`, `"revision":"bogus"`} {
		expectErr("save-real-estate-property", propJSON("prop-b", "Stale", staleRev), "revision_conflict", "")
	}
	p3 := operationResult(t, c, propJSON("prop-b", "Oak Home v3", `"revision":2`), "ops", "save-real-estate-property")
	if got := rawField(p3, "revision"); got != `"3"` {
		t.Fatalf("save-real-estate-property(legacy 2) revision = %s, want \"3\"", got)
	}
	projRE := operationResult(t, c, `{"propertyId":"prop-b","taxContext":{"taxYear":2026,"filingStatus":"single","baselineOrdinaryTaxableIncome":{"currency":"USD","amount":"180000.00"}},"sale":{"saleDate":"2026-06-15","grossSaleProceeds":{"currency":"USD","amount":"620000.00"},"sellingCosts":{"currency":"USD","amount":"37200.00"}}}`, "ops", "project-real-estate")
	if got := rawField(projRE, "propertyRevision"); got != `"3"` {
		t.Fatalf("project-real-estate propertyRevision = %s, want \"3\" (full=%s)", got, projRE)
	}
	for _, bad := range []string{`{"id":"prop-b","revision":""}`, `{"id":"prop-b","revision":"0"}`, `{"id":"prop-b","revision":0}`} {
		expectErr("archive-real-estate-property", bad, "invalid_input", "/revision")
	}
	expectErr("archive-real-estate-property", `{"id":"prop-b","revision":"2"}`, "revision_conflict", "")
	p4 := operationResult(t, c, `{"id":"prop-b","revision":"3"}`, "ops", "archive-real-estate-property")
	if got := rawField(p4, "revision"); got != `"4"` {
		t.Fatalf("archive-real-estate-property revision = %s, want \"4\"", got)
	}

	// Verify Go API parity against the same SQLite database.
	h, err := planning.Open(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()

	gotAcct, err := h.InvestmentAccount(ctx, "acct-main")
	if err != nil || gotAcct.Revision != "3" {
		t.Fatalf("Go InvestmentAccount parity: %+v (%v)", gotAcct, err)
	}
	if v, ok := gotAcct.Account.Balance.Value(); !ok || v.Cents() != 1234767 {
		t.Fatalf("Go InvestmentAccount non-round balance = %+v (%v), want 1234767", v, ok)
	}
	gotGrant, err := h.GetEquityGrant(ctx, "rsu-b")
	if err != nil || gotGrant.Revision != "4" || !gotGrant.Grant.Archived {
		t.Fatalf("Go GetEquityGrant parity: %+v (%v)", gotGrant, err)
	}
	gotProp, err := h.GetRealEstateProperty(ctx, "prop-b")
	if err != nil || gotProp.Revision != "4" || !gotProp.Property.Archived || gotProp.Property.PurchasePrice.Cents() != 40000007 {
		t.Fatalf("Go GetRealEstateProperty parity: %+v (%v)", gotProp, err)
	}
	gotReceipts, err := h.ListHSAReceipts(ctx, planning.HSAReceiptFilter{HSAAccountID: "acct-main", IncludeArchived: true})
	if err != nil || len(gotReceipts) != 3 {
		t.Fatalf("Go ListHSAReceipts parity: %+v (%v)", gotReceipts, err)
	}
}

func TestBrokerageEquityHSARealEstateRevisionBoundariesGoBackends(t *testing.T) {
	ctx := t.Context()

	assertInvalidAtRevision := func(t *testing.T, label string, err error) {
		t.Helper()
		if !errors.Is(err, planning.ErrInvalidInput) {
			t.Fatalf("%s: got %v, want ErrInvalidInput", label, err)
		}
		if ptr, ok := planning.InputPointer(err); !ok || ptr != "/revision" {
			t.Fatalf("%s: pointer = (%q, %v), want (/revision, true) [err=%v]", label, ptr, ok, err)
		}
	}

	for _, backend := range []string{"memory", "sqlite", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			var (
				h   *planning.Household
				err error
			)
			switch backend {
			case "memory":
				h, err = planning.WithStore(memory.New())
			case "sqlite":
				h, err = planning.Open(ctx, filepath.Join(t.TempDir(), "rev-domains.sqlite"))
			case "postgres":
				target := disposablePostgres(t)
				h, err = planning.Open(ctx, target)
			}
			if err != nil {
				t.Fatal(err)
			}
			defer h.Close()

			// 1. SaveInvestmentAccount create / "0" / conflict / edit
			acct := planning.InvestmentAccount{
				ID: "hsa-go", Name: "Go HSA", Owners: []string{"Alex"}, Institution: "Cedar",
				Kind: "hsa", OpenedOn: "2020-01-01", AsOf: "2026-01-31",
				Balance: planning.KnownBalance(planning.USDFromCents(1234567)),
			}
			_, err = h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{Account: acct, Revision: "0"})
			assertInvalidAtRevision(t, "SaveInvestmentAccount(\"0\")", err)
			if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{Account: acct, Revision: "1"}); !errors.Is(err, planning.ErrRevisionConflict) {
				t.Fatalf("SaveInvestmentAccount nonexistent edit = %v, want ErrRevisionConflict", err)
			}
			a1, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{Account: acct})
			if err != nil || a1.Revision != "1" {
				t.Fatalf("SaveInvestmentAccount create: %+v (%v)", a1, err)
			}
			if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{Account: acct}); !errors.Is(err, planning.ErrRevisionConflict) {
				t.Fatalf("SaveInvestmentAccount duplicate create = %v, want ErrRevisionConflict", err)
			}
			acct.Balance = planning.KnownBalance(planning.USDFromCents(1234667))
			a2, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{Account: acct, Revision: "1"})
			if err != nil || a2.Revision != "2" {
				t.Fatalf("SaveInvestmentAccount edit: %+v (%v)", a2, err)
			}
			if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{Account: acct, Revision: "1"}); !errors.Is(err, planning.ErrRevisionConflict) {
				t.Fatalf("SaveInvestmentAccount stale edit = %v, want ErrRevisionConflict", err)
			}

			// 2. SaveEquityGrant create / "0" / conflict / edit
			grant := planning.EquityGrant{
				ID: "grant-go", Kind: "rsu", Symbol: "ACME", Owner: "Alex", GrantDate: "2025-01-15",
				TotalShares: planning.WholeShares(50),
				VestingSchedule: []planning.EquityVestTranche{
					{ID: "t1", VestDate: "2026-01-15", Shares: planning.WholeShares(50)},
				},
			}
			_, err = h.SaveEquityGrant(ctx, planning.SaveEquityGrantRequest{Grant: grant, Revision: "0"})
			assertInvalidAtRevision(t, "SaveEquityGrant(\"0\")", err)
			if _, err := h.SaveEquityGrant(ctx, planning.SaveEquityGrantRequest{Grant: grant, Revision: "1"}); !errors.Is(err, planning.ErrRevisionConflict) {
				t.Fatalf("SaveEquityGrant nonexistent edit = %v, want ErrRevisionConflict", err)
			}
			g1, err := h.SaveEquityGrant(ctx, planning.SaveEquityGrantRequest{Grant: grant})
			if err != nil || g1.Revision != "1" {
				t.Fatalf("SaveEquityGrant create: %+v (%v)", g1, err)
			}
			if _, err := h.SaveEquityGrant(ctx, planning.SaveEquityGrantRequest{Grant: grant}); !errors.Is(err, planning.ErrRevisionConflict) {
				t.Fatalf("SaveEquityGrant duplicate create = %v, want ErrRevisionConflict", err)
			}
			grant.Employer = "Acme Co"
			g2, err := h.SaveEquityGrant(ctx, planning.SaveEquityGrantRequest{Grant: grant, Revision: "1"})
			if err != nil || g2.Revision != "2" {
				t.Fatalf("SaveEquityGrant edit: %+v (%v)", g2, err)
			}
			if _, err := h.SaveEquityGrant(ctx, planning.SaveEquityGrantRequest{Grant: grant, Revision: "1"}); !errors.Is(err, planning.ErrRevisionConflict) {
				t.Fatalf("SaveEquityGrant stale edit = %v, want ErrRevisionConflict", err)
			}

			// 3. SaveHSAReceipt create / "0" / conflict / edit
			rx := planning.HSAReceipt{
				ID: "rx-go", HSAAccountID: "hsa-go", ServiceDate: "2025-05-01", Provider: "Clinic",
				Amount: planning.USDFromCents(42555),
			}
			_, err = h.SaveHSAReceipt(ctx, planning.SaveHSAReceiptRequest{Receipt: rx, Revision: "0"})
			assertInvalidAtRevision(t, "SaveHSAReceipt(\"0\")", err)
			if _, err := h.SaveHSAReceipt(ctx, planning.SaveHSAReceiptRequest{Receipt: rx, Revision: "1"}); !errors.Is(err, planning.ErrRevisionConflict) {
				t.Fatalf("SaveHSAReceipt nonexistent edit = %v, want ErrRevisionConflict", err)
			}
			r1, err := h.SaveHSAReceipt(ctx, planning.SaveHSAReceiptRequest{Receipt: rx})
			if err != nil || r1.Revision != "1" {
				t.Fatalf("SaveHSAReceipt create: %+v (%v)", r1, err)
			}
			if _, err := h.SaveHSAReceipt(ctx, planning.SaveHSAReceiptRequest{Receipt: rx}); !errors.Is(err, planning.ErrRevisionConflict) {
				t.Fatalf("SaveHSAReceipt duplicate create = %v, want ErrRevisionConflict", err)
			}
			rx.Amount = planning.USDFromCents(42655)
			r2, err := h.SaveHSAReceipt(ctx, planning.SaveHSAReceiptRequest{Receipt: rx, Revision: "1"})
			if err != nil || r2.Revision != "2" {
				t.Fatalf("SaveHSAReceipt edit: %+v (%v)", r2, err)
			}
			if _, err := h.SaveHSAReceipt(ctx, planning.SaveHSAReceiptRequest{Receipt: rx, Revision: "1"}); !errors.Is(err, planning.ErrRevisionConflict) {
				t.Fatalf("SaveHSAReceipt stale edit = %v, want ErrRevisionConflict", err)
			}

			// 4. SaveRealEstateProperty create / "0" / conflict / edit
			prop := planning.RealEstateProperty{
				ID: "prop-go", Name: "Oak House", Kind: "primary_residence", Owner: "Alex",
				PurchaseDate: "2019-06-01", PurchasePrice: planning.USDFromCents(40000007),
				PrimaryResidenceStartDate: "2019-06-01", PrimaryResidenceEndDate: "2026-06-15",
			}
			_, err = h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{Property: prop, Revision: "0"})
			assertInvalidAtRevision(t, "SaveRealEstateProperty(\"0\")", err)
			if _, err := h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{Property: prop, Revision: "1"}); !errors.Is(err, planning.ErrRevisionConflict) {
				t.Fatalf("SaveRealEstateProperty nonexistent edit = %v, want ErrRevisionConflict", err)
			}
			p1, err := h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{Property: prop})
			if err != nil || p1.Revision != "1" {
				t.Fatalf("SaveRealEstateProperty create: %+v (%v)", p1, err)
			}
			if _, err := h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{Property: prop}); !errors.Is(err, planning.ErrRevisionConflict) {
				t.Fatalf("SaveRealEstateProperty duplicate create = %v, want ErrRevisionConflict", err)
			}
			prop.Name = "Oak House v2"
			p2, err := h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{Property: prop, Revision: "1"})
			if err != nil || p2.Revision != "2" {
				t.Fatalf("SaveRealEstateProperty edit: %+v (%v)", p2, err)
			}
			if _, err := h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{Property: prop, Revision: "1"}); !errors.Is(err, planning.ErrRevisionConflict) {
				t.Fatalf("SaveRealEstateProperty stale edit = %v, want ErrRevisionConflict", err)
			}
		})
	}
}
