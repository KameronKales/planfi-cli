package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/cli"
	"github.com/KameronKales/planfi-cli/internal/mcp"
	"github.com/KameronKales/planfi-cli/planning"
)

func runC3MCPSession(t *testing.T, args []string, lines ...string) []mcp.Response {
	t.Helper()
	var stdout bytes.Buffer
	stdin := strings.NewReader(strings.Join(lines, "\n") + "\n")
	if err := cli.Run(context.Background(), args, stdin, &stdout); err != nil {
		t.Fatalf("cli.Run(%v): %v\nstdout=%s", args, err, stdout.String())
	}
	var out []mcp.Response
	for _, rawLine := range strings.Split(strings.TrimSpace(stdout.String()), "\n") {
		if strings.TrimSpace(rawLine) == "" {
			continue
		}
		var resp mcp.Response
		if err := json.Unmarshal([]byte(rawLine), &resp); err != nil {
			t.Fatalf("unmarshal MCP frame %q: %v", rawLine, err)
		}
		out = append(out, resp)
	}
	return out
}

func decodeC3MCPToolResult(t *testing.T, resp mcp.Response) (mcp.CallToolResult, map[string]any) {
	t.Helper()
	if resp.Error != nil {
		t.Fatalf("unexpected MCP protocol error: %+v", resp.Error)
	}
	raw, err := json.Marshal(resp.Result)
	if err != nil {
		t.Fatal(err)
	}
	var callRes mcp.CallToolResult
	if err := json.Unmarshal(raw, &callRes); err != nil {
		t.Fatalf("unmarshal CallToolResult: %v (%s)", err, raw)
	}
	if len(callRes.Content) == 0 {
		t.Fatalf("empty MCP tool content: %+v", callRes)
	}
	var obj map[string]any
	if err := json.Unmarshal([]byte(callRes.Content[0].Text), &obj); err != nil {
		t.Fatalf("unmarshal MCP text JSON: %v (%s)", err, callRes.Content[0].Text)
	}
	return callRes, obj
}

func assertJSONEqual(t *testing.T, label string, wantVal any, gotRaw json.RawMessage) {
	t.Helper()
	wantRaw, err := json.Marshal(wantVal)
	if err != nil {
		t.Fatalf("%s: marshal want: %v", label, err)
	}
	var wantDoc, gotDoc any
	if err := json.Unmarshal(wantRaw, &wantDoc); err != nil {
		t.Fatalf("%s: unmarshal want: %v", label, err)
	}
	if err := json.Unmarshal(gotRaw, &gotDoc); err != nil {
		t.Fatalf("%s: unmarshal got: %v (%s)", label, err, gotRaw)
	}
	if !reflect.DeepEqual(wantDoc, gotDoc) {
		t.Fatalf("%s mismatch:\nwant: %s\ngot:  %s", label, wantRaw, gotRaw)
	}
}

func mcpCallOpRequest(id int, op string, req any) string {
	frame, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "planfi_run_op",
			"arguments": map[string]any{
				"operation": op,
				"request":   req,
			},
		},
	})
	return string(frame)
}

func TestOtherAssetsAndPropertySummaryCasesF1ThroughF6Parity(t *testing.T) {
	c := isolatedCLI(t)
	ctx := context.Background()

	type cliErrDetail struct {
		Code, Message, Pointer string
	}
	callCLIOp := func(db, op string, body any) json.RawMessage {
		t.Helper()
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		return operationResult(t, c, string(raw), "--db", db, "ops", op, "-")
	}
	callCLIErr := func(db, op string, body any) cliErrDetail {
		t.Helper()
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		out, err := c.call(string(raw), "--json", "--db", db, "ops", op, "-")
		if err == nil {
			t.Fatalf("expected CLI error for %s, got success: %s", op, out)
		}
		var env envelope
		if uerr := json.Unmarshal([]byte(out), &env); uerr != nil || env.APIVersion != 1 || env.OK || env.Error == nil {
			t.Fatalf("invalid error envelope for %s: %s (err=%v)", op, out, uerr)
		}
		return cliErrDetail{Code: env.Error.Code, Message: env.Error.Message, Pointer: env.Error.Pointer}
	}

	// =========================================================================
	// Case F-1: OtherAsset Net Worth, $0.00 vs Unvalued, Bi-Temporal, EUR FX & Zero Delta
	// =========================================================================
	t.Run("F1_OtherAssetNetWorthAndParity", func(t *testing.T) {
		goDB := filepath.Join(c.dir, "f1-go.sqlite")
		cliDB := filepath.Join(c.dir, "f1-cli.sqlite")

		h, err := planning.Open(ctx, goDB)
		if err != nil {
			t.Fatal(err)
		}
		defer h.Close()

		// Seed identical $10,000.00 opening cash on 2026-01-01.
		if _, err := h.SetOpeningCash(ctx, "2026-01-01", planning.USDFromCents(10000_00), ""); err != nil {
			t.Fatal(err)
		}
		callCLIOp(cliDB, "set-opening-cash", map[string]any{
			"date":   "2026-01-01",
			"amount": map[string]any{"currency": "USD", "amount": "10000.00"},
		})

		// Control: 0 OtherAsset -> $10,000.00 known, 0 missing.
		goControl, err := h.HouseholdCurrencyReport(ctx, planning.HouseholdCurrencyReportRequest{AsOf: "2026-06-30"})
		if err != nil {
			t.Fatal(err)
		}
		if goControl.NetWorth.Status != "known" || goControl.NetWorth.Value.Amount != "10000.00" || goControl.MissingAccountCount != 0 {
			t.Fatalf("F-1 control Go report unexpected: %+v", goControl)
		}
		cliControl := callCLIOp(cliDB, "household-currency-report", map[string]any{"asOf": "2026-06-30"})
		assertJSONEqual(t, "F-1 control Go vs CLI", goControl, cliControl)

		// Add llc-1 ($25,000.07, costBasis $10,000.00) and boat-1 ($0.00).
		llcVal := planning.USDFromCents(25000_07)
		llcBasis := planning.USDFromCents(10000_00)
		boatVal := planning.USDFromCents(0)
		for _, req := range []planning.SaveOtherAssetRequest{
			{
				EffectiveAt: "2026-03-01",
				Payload: planning.OtherAsset{
					ID: "llc-1", Kind: planning.OtherAssetPrivateBusiness, Name: "Family Holdings LLC",
					ValuationUSD: &llcVal, ValuedAsOf: "2026-03-01", CostBasisUSD: &llcBasis,
				},
			},
			{
				EffectiveAt: "2026-04-01",
				Payload: planning.OtherAsset{
					ID: "boat-1", Kind: planning.OtherAssetBoat, Name: "Lake Skiff",
					ValuationUSD: &boatVal, ValuedAsOf: "2026-04-01",
				},
			},
		} {
			if _, err := h.SaveOtherAsset(ctx, req); err != nil {
				t.Fatal(err)
			}
			callCLIOp(cliDB, "save-other-asset", req)
		}

		// As of 2026-06-30: $35,000.07 known (costBasis excluded; boat-1 observable $0.00).
		goKnown, err := h.HouseholdCurrencyReport(ctx, planning.HouseholdCurrencyReportRequest{AsOf: "2026-06-30"})
		if err != nil {
			t.Fatal(err)
		}
		if goKnown.NetWorth.Status != "known" || goKnown.NetWorth.Value.Amount != "35000.07" || goKnown.KnownNetWorth.Amount != "35000.07" {
			t.Fatalf("F-1 known net worth = %+v, want $35,000.07", goKnown)
		}
		cliKnown := callCLIOp(cliDB, "household-currency-report", map[string]any{"asOf": "2026-06-30"})
		assertJSONEqual(t, "F-1 known Go vs CLI", goKnown, cliKnown)

		// Bi-temporal as of 2026-02-28 (before llc-1 effectiveAt): $10,000.00.
		goBefore, err := h.HouseholdCurrencyReport(ctx, planning.HouseholdCurrencyReportRequest{AsOf: "2026-02-28"})
		if err != nil {
			t.Fatal(err)
		}
		if goBefore.NetWorth.Status != "known" || goBefore.NetWorth.Value.Amount != "10000.00" {
			t.Fatalf("F-1 before effectiveAt = %+v, want $10,000.00", goBefore)
		}
		cliBefore := callCLIOp(cliDB, "household-currency-report", map[string]any{"asOf": "2026-02-28"})
		assertJSONEqual(t, "F-1 before Go vs CLI", goBefore, cliBefore)

		// Add unvalued note-1 -> knownNetWorth=$35,000.07, missingAccountCount=1, netWorth=unknown(incomplete-inputs).
		noteReq := planning.SaveOtherAssetRequest{
			EffectiveAt: "2026-05-01",
			Payload:     planning.OtherAsset{ID: "note-1", Kind: planning.OtherAssetNote, Name: "Family Note"},
		}
		if _, err := h.SaveOtherAsset(ctx, noteReq); err != nil {
			t.Fatal(err)
		}
		callCLIOp(cliDB, "save-other-asset", noteReq)

		goWithUnvalued, err := h.HouseholdCurrencyReport(ctx, planning.HouseholdCurrencyReportRequest{AsOf: "2026-06-30"})
		if err != nil {
			t.Fatal(err)
		}
		if goWithUnvalued.KnownNetWorth.Amount != "35000.07" || goWithUnvalued.MissingAccountCount != 1 || goWithUnvalued.NetWorth.Status != "unknown" || goWithUnvalued.NetWorth.Reason != "incomplete-inputs" {
			t.Fatalf("F-1 unvalued report = %+v", goWithUnvalued)
		}
		cliWithUnvalued := callCLIOp(cliDB, "household-currency-report", map[string]any{"asOf": "2026-06-30"})
		assertJSONEqual(t, "F-1 unvalued Go vs CLI", goWithUnvalued, cliWithUnvalued)

		// Verify read-only MCP produces identical household-currency-report and list-other-assets.
		mcpResps := runC3MCPSession(t, []string{"--db", cliDB, "mcp"},
			`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`,
			`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
			mcpCallOpRequest(2, "household-currency-report", map[string]any{"asOf": "2026-06-30"}),
			mcpCallOpRequest(3, "list-other-assets", map[string]any{}),
		)
		resHC, objHC := decodeC3MCPToolResult(t, mcpResps[1])
		if resHC.IsError {
			t.Fatalf("MCP household-currency-report failed: %+v", objHC)
		}
		mcpHCRaw, _ := json.Marshal(objHC["result"])
		assertJSONEqual(t, "F-1 unvalued Go vs MCP", goWithUnvalued, mcpHCRaw)

		resList, objList := decodeC3MCPToolResult(t, mcpResps[2])
		if resList.IsError {
			t.Fatalf("MCP list-other-assets failed: %+v", objList)
		}
		if len(objList["result"].([]any)) != 3 {
			t.Fatalf("MCP list-other-assets count = %d, want 3", len(objList["result"].([]any)))
		}

		// EUR FX conversion: 1 USD = 0.90 EUR -> $25,000.07 converts to €22,500.06.
		fxReq := planning.SaveExchangeRatesRequest{
			Rates: []planning.StatementQuote{{BaseCurrency: "USD", QuoteCurrency: "EUR", Rate: "0.90", Date: "2026-06-30", Source: "synthetic"}},
		}
		if _, err := h.SaveExchangeRates(ctx, fxReq); err != nil {
			t.Fatal(err)
		}
		if _, err := h.SetReportingCurrency(ctx, planning.ReportingCurrency{Currency: "EUR"}); err != nil {
			t.Fatal(err)
		}
		callCLIOp(cliDB, "save-exchange-rates", fxReq)
		callCLIOp(cliDB, "set-reporting-currency", map[string]any{"currency": "EUR"})

		goEUR, err := h.HouseholdCurrencyReport(ctx, planning.HouseholdCurrencyReportRequest{AsOf: "2026-06-30"})
		if err != nil {
			t.Fatal(err)
		}
		foundLLC := false
		for _, acct := range goEUR.Accounts {
			if acct.Source == "other-asset" && acct.ID == "llc-1" {
				foundLLC = true
				if acct.Reported.Status != "known" || acct.Reported.Value.Currency != "EUR" || acct.Reported.Value.Amount != "22500.06" {
					t.Fatalf("F-1 EUR llc-1 = %+v, want EUR 22500.06", acct.Reported)
				}
			}
		}
		if !foundLLC {
			t.Fatalf("F-1 EUR missing llc-1 row: %+v", goEUR.Accounts)
		}
		cliEUR := callCLIOp(cliDB, "household-currency-report", map[string]any{"asOf": "2026-06-30"})
		assertJSONEqual(t, "F-1 EUR Go vs CLI", goEUR, cliEUR)
	})

	// =========================================================================
	// Case F-2: Secret / Seed-Phrase Rejection Boundary
	// =========================================================================
	t.Run("F2_SecretRejectionBoundary", func(t *testing.T) {
		cliDB := filepath.Join(c.dir, "f2-cli.sqlite")

		// (a) Benign custody note succeeds at rev 1.
		okRes := callCLIOp(cliDB, "save-other-asset", map[string]any{
			"effectiveAt": "2026-06-01",
			"payload": map[string]any{
				"id":          "crypto-1",
				"kind":        "crypto_custody",
				"name":        "Cold Storage Hardware",
				"custodyNote": "2-of-3 hardware signers; steel backup instructions in family binder.",
			},
		})
		var okEnv struct {
			Revision string `json:"revision"`
		}
		if err := json.Unmarshal(okRes, &okEnv); err != nil || okEnv.Revision != "1" {
			t.Fatalf("F-2(a) expected rev 1, got %s (err=%v)", okRes, err)
		}

		// (b) 12-word BIP-39 test phrase & (c) 0x+64-hex, xprv, PEM, unknown seedPhrase field.
		bip39 := "abandon ability able about above absent absorb abstract absurd abuse access accident"
		hexKey := "0x" + strings.Repeat("de", 32)
		xprv := "xprv" + strings.Repeat("A", 50)
		pemBlock := "-----BEGIN " + "PRIVATE KEY-----\nabcd\n-----END " + "PRIVATE KEY-----"

		for _, tc := range []struct {
			name        string
			payload     map[string]any
			wantPointer string
			neverEcho   string
		}{
			{
				name:        "bip39",
				payload:     map[string]any{"id": "bad-bip39", "kind": "crypto_custody", "name": "Bad", "custodyNote": bip39},
				wantPointer: "/payload/custodyNote",
				neverEcho:   "abandon",
			},
			{
				name:        "hex256",
				payload:     map[string]any{"id": "bad-hex", "kind": "crypto_custody", "name": "Bad", "custodyNote": "key " + hexKey},
				wantPointer: "/payload/custodyNote",
				neverEcho:   strings.Repeat("de", 8),
			},
			{
				name:        "xprv",
				payload:     map[string]any{"id": "bad-xprv", "kind": "crypto_custody", "name": "Bad", "custodyNote": xprv},
				wantPointer: "/payload/custodyNote",
				neverEcho:   "xprvAAAA",
			},
			{
				name:        "pem",
				payload:     map[string]any{"id": "bad-pem", "kind": "crypto_custody", "name": "Bad", "custodyNote": pemBlock},
				wantPointer: "/payload/custodyNote",
				neverEcho:   "BEGIN ",
			},
			{
				name:        "unknown_seedPhrase",
				payload:     map[string]any{"id": "bad-field", "kind": "crypto_custody", "name": "Bad", "seedPhrase": "secret"},
				wantPointer: "/payload/seedPhrase",
				neverEcho:   "secret",
			},
		} {
			d := callCLIErr(cliDB, "save-other-asset", map[string]any{
				"effectiveAt": "2026-06-02",
				"payload":     tc.payload,
			})
			if d.Code != "invalid_input" || d.Pointer != tc.wantPointer {
				t.Fatalf("F-2 %s: got code=%q pointer=%q msg=%q, want invalid_input at %q", tc.name, d.Code, d.Pointer, d.Message, tc.wantPointer)
			}
			if tc.neverEcho != "" && strings.Contains(d.Message, tc.neverEcho) {
				t.Fatalf("F-2 %s: sanitized error echoed %q: %q", tc.name, tc.neverEcho, d.Message)
			}
		}

		// Verify 0 rejected assets were persisted.
		listRaw := callCLIOp(cliDB, "list-other-assets", map[string]any{})
		var items []any
		if err := json.Unmarshal(listRaw, &items); err != nil || len(items) != 1 {
			t.Fatalf("F-2 expected only 1 persisted asset, got %s", listRaw)
		}
	})

	// =========================================================================
	// Case F-3: Zero-Delta Budget/Card/Loan Metadata + Invalid Format Rejections
	// =========================================================================
	t.Run("F3_ZeroDeltaMetadataAndValidation", func(t *testing.T) {
		cliDB := filepath.Join(c.dir, "f3-cli.sqlite")

		callCLIOp(cliDB, "set-opening-cash", map[string]any{
			"date":   "2026-05-01",
			"amount": map[string]any{"currency": "USD", "amount": "1000.07"},
		})
		card1Raw := callCLIOp(cliDB, "save-card", map[string]any{
			"id": "everyday", "name": "Everyday Rewards", "closingDay": 25, "paymentDay": 18,
		})
		var card1 struct{ Revision string }
		_ = json.Unmarshal(card1Raw, &card1)

		entry1Raw := callCLIOp(cliDB, "save-entry", map[string]any{
			"entry": map[string]any{
				"id": "electric", "name": "City Electric", "kind": "expense", "category": "utilities",
				"cardId": "everyday", "frequency": "monthly", "startDate": "2026-05-01",
				"amount": map[string]any{"currency": "USD", "amount": "149.99"},
			},
		})
		var entry1 struct{ Revision string }
		_ = json.Unmarshal(entry1Raw, &entry1)

		loan1Raw := callCLIOp(cliDB, "save-lender-loan", map[string]any{
			"id": "home-mtg", "date": "2026-05-01",
			"principal": map[string]any{"currency": "USD", "amount": "400000.00"},
		})
		var loan1 struct{ Revision string }
		_ = json.Unmarshal(loan1Raw, &loan1)

		// Snapshot baseline outputs before attaching C3 operational metadata.
		baseMonth := callCLIOp(cliDB, "budget-month", map[string]any{"month": "2026-05"})
		baseCal := callCLIOp(cliDB, "budget-calendar", map[string]any{
			"month": "2026-05", "reserveFloor": map[string]any{"currency": "USD", "amount": "100.00"},
		})
		baseCards := callCLIOp(cliDB, "upcoming-card-statements", map[string]any{"paymentMonth": "2026-06"})
		baseLoan := callCLIOp(cliDB, "get-loan-register", map[string]any{"loanId": "home-mtg", "date": "2026-05-31"})

		// Seed property + person entity and attach full metadata.
		callCLIOp(cliDB, "save-household-entity", map[string]any{
			"effectiveAt": "2026-05-01",
			"payload":     map[string]any{"id": "alex", "kind": "person", "displayName": "Alex Rivera"},
		})
		callCLIOp(cliDB, "save-real-estate-property", map[string]any{
			"property": map[string]any{
				"id": "main-home", "name": "Main Home", "kind": "primary_residence", "owner": "Alex",
				"purchaseDate": "2024-06-01", "purchasePrice": map[string]any{"currency": "USD", "amount": "500000.00"},
				"primaryResidenceStartDate": "2024-06-01", "primaryResidenceEndDate": "2026-06-30",
			},
		})
		callCLIOp(cliDB, "save-card", map[string]any{
			"id": "everyday", "name": "Everyday Rewards", "closingDay": 25, "paymentDay": 18,
			"autopayAccountId": "joint-checking", "primaryHolderEntityRef": "entity:alex",
			"revision": card1.Revision,
		})
		callCLIOp(cliDB, "save-entry", map[string]any{
			"revision": entry1.Revision,
			"entry": map[string]any{
				"id": "electric", "name": "City Electric", "kind": "expense", "category": "utilities",
				"cardId": "everyday", "frequency": "monthly", "startDate": "2026-05-01",
				"amount": map[string]any{"currency": "USD", "amount": "149.99"},
				"obligationMeta": map[string]any{
					"linkedPropertyId": "main-home", "provider": "City Power", "accountNumberLast4": "4821",
					"autopay": true, "paymentMethodRef": "card:everyday", "portalUrl": "https://power.example.invalid/pay",
				},
			},
		})
		callCLIOp(cliDB, "save-lender-loan", map[string]any{
			"id": "home-mtg", "date": "2026-05-01",
			"principal":  map[string]any{"currency": "USD", "amount": "400000.00"},
			"propertyId": "main-home", "autopayAccountId": "joint-checking",
			"revision": loan1.Revision,
		})

		// Verify exact 0-cent delta across BudgetMonth, CashCalendar, UpcomingCardStatements, and LoanRegister!
		afterMonth := callCLIOp(cliDB, "budget-month", map[string]any{"month": "2026-05"})
		afterCal := callCLIOp(cliDB, "budget-calendar", map[string]any{
			"month": "2026-05", "reserveFloor": map[string]any{"currency": "USD", "amount": "100.00"},
		})
		afterCards := callCLIOp(cliDB, "upcoming-card-statements", map[string]any{"paymentMonth": "2026-06"})
		afterLoan := callCLIOp(cliDB, "get-loan-register", map[string]any{"loanId": "home-mtg", "date": "2026-05-31"})

		if !bytes.Equal(bytes.TrimSpace(baseMonth), bytes.TrimSpace(afterMonth)) {
			t.Fatalf("F-3 BudgetMonth changed after metadata:\nbase=%s\nafter=%s", baseMonth, afterMonth)
		}
		if !bytes.Equal(bytes.TrimSpace(baseCal), bytes.TrimSpace(afterCal)) {
			t.Fatalf("F-3 CashCalendar changed after metadata:\nbase=%s\nafter=%s", baseCal, afterCal)
		}
		if !bytes.Equal(bytes.TrimSpace(baseCards), bytes.TrimSpace(afterCards)) {
			t.Fatalf("F-3 UpcomingCardStatements changed after metadata:\nbase=%s\nafter=%s", baseCards, afterCards)
		}
		var baseLoanObj, afterLoanObj map[string]any
		_ = json.Unmarshal(baseLoan, &baseLoanObj)
		_ = json.Unmarshal(afterLoan, &afterLoanObj)
		if !reflect.DeepEqual(baseLoanObj["remainingDebt"], afterLoanObj["remainingDebt"]) {
			t.Fatalf("F-3 LoanRegister remainingDebt changed: base=%v after=%v", baseLoanObj["remainingDebt"], afterLoanObj["remainingDebt"])
		}

		// Verify list-cards returns updated card metadata.
		listedCards := callCLIOp(cliDB, "list-cards", map[string]any{})
		var cards []planning.SavedCard
		if err := json.Unmarshal(listedCards, &cards); err != nil || len(cards) != 1 || cards[0].AutopayAccountID != "joint-checking" || cards[0].PrimaryHolderEntityRef != "entity:alex" {
			t.Fatalf("F-3 list-cards unexpected: %s", listedCards)
		}

		// Invalid formats/schemes/contradictions fail closed with JSON Pointer.
		for _, tc := range []struct {
			name        string
			meta        map[string]any
			cardID      string
			wantPointer string
		}{
			{"5-digit last4", map[string]any{"accountNumberLast4": "12345"}, "", "/entry/obligationMeta/accountNumberLast4"},
			{"http url", map[string]any{"portalUrl": "http://power.example.invalid"}, "", "/entry/obligationMeta/portalUrl"},
			{"javascript url", map[string]any{"portalUrl": "javascript:alert(1)"}, "", "/entry/obligationMeta/portalUrl"},
			{"creds url", map[string]any{"portalUrl": "https://u:p@power.example.invalid"}, "", "/entry/obligationMeta/portalUrl"},
			{"contradictory account on cardId", map[string]any{"paymentMethodRef": "account:checking"}, "everyday", "/entry/obligationMeta/paymentMethodRef"},
		} {
			entry := map[string]any{
				"id": "bad-meta", "name": "Bad", "kind": "expense", "frequency": "monthly",
				"startDate": "2026-05-01", "amount": map[string]any{"currency": "USD", "amount": "50.00"},
				"obligationMeta": tc.meta,
			}
			if tc.cardID != "" {
				entry["cardId"] = tc.cardID
			}
			d := callCLIErr(cliDB, "save-entry", map[string]any{"entry": entry})
			if d.Code != "invalid_input" || d.Pointer != tc.wantPointer {
				t.Fatalf("F-3 %s: got code=%q pointer=%q, want invalid_input at %q", tc.name, d.Code, d.Pointer, tc.wantPointer)
			}
		}
	})

	// =========================================================================
	// Cases F-4 & F-5: PropertySummary Rollup, Deduplication, PMI Boundary,
	// §121 Basis, Sum-Then-Divide, Multi-Property Isolation & MCP Parity
	// =========================================================================
	t.Run("F4_F5_PropertySummaryRollupAndIsolation", func(t *testing.T) {
		goDB := filepath.Join(c.dir, "f45-go.sqlite")
		cliDB := filepath.Join(c.dir, "f45-cli.sqlite")

		seedF4F5 := func(dbPath string) {
			t.Helper()
			h, err := planning.Open(ctx, dbPath)
			if err != nil {
				t.Fatal(err)
			}
			defer h.Close()

			for _, ent := range []planning.HouseholdEntity{
				{ID: "alex", Kind: planning.HouseholdEntityPerson, DisplayName: "Alex Rivera"},
				{ID: "ren", Kind: planning.HouseholdEntityPerson, DisplayName: "Ren Rivera"},
			} {
				if _, err := h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{EffectiveAt: "2024-06-01", Payload: ent}); err != nil {
					t.Fatal(err)
				}
			}

			// Mortgage mtg-1 with PMI $125/mo for 24 months starting 2024-06-01.
			term := 360
			pi := planning.USDFromCents(2398_20)
			escrow := planning.USDFromCents(2400_00)
			if _, err := h.SaveLenderLoan(ctx, planning.LenderLoan{
				ID: "mtg-1", Date: "2024-06-01", Principal: planning.USDFromCents(400000_00),
				OpeningEscrow: &escrow, OriginalTermMonths: &term, MonthlyPI: &pi,
				PMI:              &planning.MortgagePMIQuote{Monthly: planning.USDFromCents(125_00), Months: 24},
				AutopayAccountID: "joint-checking",
			}); err != nil {
				t.Fatal(err)
			}

			// Main home referencing mtg-1 + $3,250.50 costBasisAdjustmentUsd.
			adj := planning.USDFromCents(3250_50)
			if _, err := h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{
				Property: planning.RealEstateProperty{
					ID: "main-home", Name: "Main Street Home", Kind: "primary_residence", Owner: "Alex & Ren",
					PurchaseDate: "2024-06-01", PurchasePrice: planning.USDFromCents(500000_00),
					ClosingCosts: planning.USDFromCents(12500_00), CapitalImprovements: planning.USDFromCents(15000_00),
					CostBasisAdjustmentUSD: &adj, PrimaryResidenceStartDate: "2024-06-01", PrimaryResidenceEndDate: "2026-06-15",
					LenderLoanID: "mtg-1",
				},
			}); err != nil {
				t.Fatal(err)
			}

			// Also set mtg-1.PropertyID = "main-home" to verify bidirectional deduplication!
			loans, err := h.ListLenderLoans(ctx, planning.ListLenderLoansRequest{})
			if err != nil {
				t.Fatal(err)
			}
			mtg := loans[0]
			mtg.PropertyID = "main-home"
			if _, err := h.SaveLenderLoan(ctx, mtg); err != nil {
				t.Fatal(err)
			}

			// Payment on 2026-05-01: $500 P / $1,898.20 I / $600 E -> debt $399,500.00, escrow $3,000.00.
			posting, err := h.SaveManualPosting(ctx, planning.ManualPostingRequest{
				ID: "mtg-pay-may", Destination: "joint-checking", Date: "2026-05-01",
				Payee: "First Mortgage Servicer", Amount: planning.USDFromCents(-2998_20),
			})
			if err != nil {
				t.Fatal(err)
			}
			escrowPay := planning.USDFromCents(600_00)
			if _, err := h.RecordLoanPayment(ctx, planning.RecordLoanPaymentRequest{
				LoanID: "mtg-1", Destination: "joint-checking", FITID: posting.FITID, Revision: posting.Revision,
				Principal: planning.USDFromCents(500_00), Interest: planning.USDFromCents(1898_20), Escrow: &escrowPay,
			}); err != nil {
				t.Fatal(err)
			}

			// Cards: everyday (with autopayAccountId) and cabin-card (missing autopayAccountId).
			if _, err := h.SaveCard(ctx, planning.SaveCardRequest{
				ID: "everyday", Name: "Everyday Rewards", ClosingDay: 25, PaymentDay: 18,
				AutopayAccountID: "joint-checking", PrimaryHolderEntityRef: "entity:alex",
				AuthorizedUserEntityRefs: []string{"entity:ren"},
			}); err != nil {
				t.Fatal(err)
			}
			if _, err := h.SaveCard(ctx, planning.SaveCardRequest{
				ID: "cabin-card", Name: "Cabin Card", ClosingDay: 20, PaymentDay: 15,
			}); err != nil {
				t.Fatal(err)
			}

			// Active bills on main-home + 1 ended bill.
			autoTrue := true
			bills := []planning.Entry{
				{
					ID: "electric", Name: "City Electric", Kind: planning.Expense, Category: "utilities",
					CardID: "everyday", Frequency: planning.Monthly, StartDate: "2026-01-01", Amount: planning.USDFromCents(149_99),
					ObligationMeta: &planning.RecurringObligationMeta{
						LinkedPropertyID: "main-home", Provider: "City Power", AccountNumberLast4: "4821",
						Autopay: &autoTrue, PaymentMethodRef: "card:everyday", PortalURL: "https://power.example.invalid/pay",
					},
				},
				{
					ID: "water", Name: "City Water", Kind: planning.Expense, Category: "utilities",
					Frequency: planning.Quarterly, StartDate: "2026-01-01", Amount: planning.USDFromCents(100_01),
					ObligationMeta: &planning.RecurringObligationMeta{
						LinkedPropertyID: "main-home", Provider: "Metro Water", Autopay: &autoTrue,
						PaymentMethodRef: "account:joint-checking",
					},
				},
				{
					ID: "lawn", Name: "Lawn Service", Kind: planning.Expense, Category: "maintenance",
					Frequency: planning.Weekly, StartDate: "2026-01-01", Amount: planning.USDFromCents(45_00),
					ObligationMeta: &planning.RecurringObligationMeta{
						LinkedPropertyID: "main-home", Provider: "Green Lawn", Autopay: &autoTrue,
						PaymentMethodRef: "account:joint-checking",
					},
				},
				{
					ID: "hoa", Name: "HOA Annual Dues", Kind: planning.Expense, Category: "hoa",
					Frequency: planning.Annual, StartDate: "2026-01-01", Amount: planning.USDFromCents(600_00),
					ObligationMeta: &planning.RecurringObligationMeta{
						LinkedPropertyID: "main-home", Provider: "Main Street HOA", Autopay: &autoTrue,
						PaymentMethodRef: "account:joint-checking",
					},
				},
				{
					ID: "ended-gas", Name: "Old Gas Plan", Kind: planning.Expense, Category: "utilities",
					Frequency: planning.Monthly, StartDate: "2025-01-01", EndDate: "2025-12-31", Amount: planning.USDFromCents(80_00),
					ObligationMeta: &planning.RecurringObligationMeta{
						LinkedPropertyID: "main-home", Provider: "Old Gas", Autopay: &autoTrue,
						PaymentMethodRef: "account:joint-checking",
					},
				},
			}
			for _, e := range bills {
				if _, err := h.SaveEntry(ctx, e, ""); err != nil {
					t.Fatalf("SaveEntry %s: %v", e.ID, err)
				}
			}

			// Verified deed & capital_improvement docs + C1 ownership edge on main-home.
			for _, d := range []planning.DocumentRef{
				{
					ID: "main-deed", Kind: planning.DocumentKindDeed, Title: "Main Home Deed",
					URI: "file:///demo/main-deed.pdf", SHA256: strings.Repeat("a", 64),
					EffectiveDate: "2024-06-01", VerifiedAt: "2026-05-01T12:00:00Z",
					LinkedRefs: []planning.AssetRef{"property:main-home"},
				},
				{
					ID: "main-roof", Kind: planning.DocumentKindCapitalImprovement, Title: "Roof Receipt",
					URI: "file:///demo/main-roof.pdf", SHA256: strings.Repeat("b", 64),
					EffectiveDate: "2025-07-01", VerifiedAt: "2026-05-01T12:00:00Z",
					LinkedRefs: []planning.AssetRef{"property:main-home"},
				},
			} {
				if _, err := h.SaveDocumentRef(ctx, planning.SaveDocumentRefRequest{EffectiveAt: "2026-05-01", Payload: d}); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := h.SaveOwnershipEdge(ctx, planning.SaveOwnershipEdgeRequest{
				EffectiveAt: "2026-05-01",
				Payload: planning.OwnershipEdge{
					AssetRef:         "property:main-home",
					CurrentTitling:   planning.OwnershipTitle{Kind: planning.OwnershipTitleJoint, HolderRefs: []planning.AssetRef{"entity:alex", "entity:ren"}},
					TargetTitling:    planning.OwnershipTitle{Kind: planning.OwnershipTitleJoint, HolderRefs: []planning.AssetRef{"entity:alex", "entity:ren"}},
					FundingStatus:    planning.OwnershipFundingIntentionallyOutside,
					Owners:           []planning.OwnershipShare{{EntityRef: "entity:alex", Bps: 5000}, {EntityRef: "entity:ren", Bps: 5000}},
					Beneficiaries:    planning.BeneficiaryDesignations{Applicability: planning.BeneficiaryApplicabilityNotApplicable},
					TransferEvidence: planning.TransferEvidenceSurvivorship,
					VerifiedAsOf:     "2026-05-01",
				},
			}); err != nil {
				t.Fatal(err)
			}

			// F-5 second property: cabin missing deed, missing OwnershipEdge, missing card autopay, unconfigured bill autopay.
			if _, err := h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{
				Property: planning.RealEstateProperty{
					ID: "cabin", Name: "Pine Lake Cabin", Kind: "primary_residence", Owner: "Alex & Ren",
					PurchaseDate: "2023-06-01", PurchasePrice: planning.USDFromCents(200000_00),
					PrimaryResidenceStartDate: "2023-06-01", PrimaryResidenceEndDate: "2026-06-15",
				},
			}); err != nil {
				t.Fatal(err)
			}
			if _, err := h.SaveEntry(ctx, planning.Entry{
				ID: "cabin-power", Name: "Cabin Power", Kind: planning.Expense, Category: "utilities",
				CardID: "cabin-card", Frequency: planning.Monthly, StartDate: "2026-01-01", Amount: planning.USDFromCents(75_00),
				ObligationMeta: &planning.RecurringObligationMeta{
					LinkedPropertyID: "cabin", Provider: "North Electric", PaymentMethodRef: "card:cabin-card",
				},
			}, ""); err != nil {
				t.Fatal(err)
			}
		}

		seedF4F5(goDB)
		seedF4F5(cliDB)

		h, err := planning.Open(ctx, goDB)
		if err != nil {
			t.Fatal(err)
		}
		defer h.Close()

		// F-4 PMI boundary on 2026-05-15 (23m < 24 -> $125.00) vs 2026-06-15 (24m >= 24 -> $0.00).
		goMay, err := h.PropertySummary(ctx, planning.PropertySummaryRequest{AsOf: "2026-05-15", PropertyID: "main-home"})
		if err != nil {
			t.Fatal(err)
		}
		if len(goMay.Properties) != 1 || len(goMay.Properties[0].Mortgages) != 1 {
			t.Fatalf("F-4 May unexpected structure: %+v", goMay)
		}
		mMay := goMay.Properties[0].Mortgages[0]
		if mMay.RemainingDebtUSD.String() != "399500.00" || mMay.EscrowBalanceUSD.String() != "3000.00" || mMay.ActiveMonthlyPMIUSD.String() != "125.00" {
			t.Fatalf("F-4 May mortgage = debt:%v escrow:%v pmi:%v", mMay.RemainingDebtUSD, mMay.EscrowBalanceUSD, mMay.ActiveMonthlyPMIUSD)
		}
		cliMay := callCLIOp(cliDB, "property-summary", map[string]any{"asOf": "2026-05-15", "propertyId": "main-home"})
		assertJSONEqual(t, "F-4 May Go vs CLI", goMay, cliMay)

		// F-4 & F-5 full household property-summary as of 2026-06-15.
		goJune, err := h.PropertySummary(ctx, planning.PropertySummaryRequest{AsOf: "2026-06-15"})
		if err != nil {
			t.Fatal(err)
		}
		if len(goJune.Properties) != 2 || goJune.Properties[0].Property.ID != "cabin" || goJune.Properties[1].Property.ID != "main-home" {
			t.Fatalf("F-5 ordering unexpected: %+v", goJune.Properties)
		}
		cabin := goJune.Properties[0]
		mainHome := goJune.Properties[1]

		if mainHome.Mortgages[0].ActiveMonthlyPMIUSD.String() != "0.00" {
			t.Fatalf("F-4 June PMI = %v, want 0.00", mainHome.Mortgages[0].ActiveMonthlyPMIUSD)
		}
		if mainHome.CostBasis.AdjustedBasisUSD.String() != "530750.50" || mainHome.CostBasis.BasisAuditStatus != planning.PropertyBasisAuditDocumented {
			t.Fatalf("F-4 basis = %+v", mainHome.CostBasis)
		}
		if mainHome.RecurringCostSummary.ActiveBillCount != 4 ||
			mainHome.RecurringCostSummary.AnnualizedRecurringBillsUSD.String() != "5139.92" ||
			mainHome.RecurringCostSummary.MonthlyEquivalentRecurringBillsUSD.String() != "428.33" {
			t.Fatalf("F-4 recurring summary = %+v", mainHome.RecurringCostSummary)
		}
		if !mainHome.Completeness.Complete || len(mainHome.Completeness.Gaps) != 0 {
			t.Fatalf("F-5 main-home gaps = %+v, want complete", mainHome.Completeness)
		}
		wantCabinGaps := []planning.PropertyGapCode{
			planning.PropertyGapMissingCardAutopay,
			planning.PropertyGapMissingDeed,
			planning.PropertyGapMissingOwnershipEdge,
			planning.PropertyGapUnconfiguredBillAutopay,
		}
		gotCabinGaps := make([]planning.PropertyGapCode, 0, len(cabin.Completeness.Gaps))
		for _, g := range cabin.Completeness.Gaps {
			gotCabinGaps = append(gotCabinGaps, g.Code)
		}
		if cabin.Completeness.Complete || !reflect.DeepEqual(gotCabinGaps, wantCabinGaps) {
			t.Fatalf("F-5 cabin completeness = complete:%v gaps:%v, want %v", cabin.Completeness.Complete, gotCabinGaps, wantCabinGaps)
		}

		// CLI & MCP parity + zero DocumentRef.uri leakage.
		cliJune := callCLIOp(cliDB, "property-summary", map[string]any{"asOf": "2026-06-15"})
		if strings.Contains(string(cliJune), "file:///") || strings.Contains(string(cliJune), `"uri"`) {
			t.Fatalf("CLI property-summary leaked DocumentRef.uri: %s", cliJune)
		}
		assertJSONEqual(t, "F-4/F-5 June Go vs CLI", goJune, cliJune)

		mcpResps := runC3MCPSession(t, []string{"--db", cliDB, "mcp"},
			`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`,
			`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
			mcpCallOpRequest(2, "property-summary", map[string]any{"asOf": "2026-06-15"}),
		)
		mcpRes, mcpObj := decodeC3MCPToolResult(t, mcpResps[1])
		if mcpRes.IsError {
			t.Fatalf("MCP property-summary failed: %+v", mcpObj)
		}
		mcpRaw, _ := json.Marshal(mcpObj["result"])
		if strings.Contains(string(mcpRaw), "file:///") || strings.Contains(string(mcpRaw), `"uri"`) {
			t.Fatalf("MCP property-summary leaked DocumentRef.uri: %s", mcpRaw)
		}
		assertJSONEqual(t, "F-4/F-5 June Go vs MCP", goJune, mcpRaw)

		// F-4 sum-then-divide trap: two quarterly $100.01 bills -> $800.08/yr -> $66.67/mo (NOT $66.68).
		trapDB := filepath.Join(c.dir, "f4-trap.sqlite")
		callCLIOp(trapDB, "save-real-estate-property", map[string]any{
			"property": map[string]any{
				"id": "trap-home", "name": "Trap Home", "kind": "primary_residence", "owner": "Alex",
				"purchaseDate": "2024-01-01", "purchasePrice": map[string]any{"currency": "USD", "amount": "300000.00"},
				"costBasisAdjustmentUsd":    map[string]any{"currency": "USD", "amount": "-2000.00"},
				"primaryResidenceStartDate": "2024-01-01", "primaryResidenceEndDate": "2026-06-15",
			},
		})
		for _, id := range []string{"q1", "q2"} {
			callCLIOp(trapDB, "save-entry", map[string]any{
				"entry": map[string]any{
					"id": id, "name": "Quarterly " + id, "kind": "expense", "category": "utilities",
					"frequency": "quarterly", "startDate": "2026-01-01",
					"amount":         map[string]any{"currency": "USD", "amount": "100.01"},
					"obligationMeta": map[string]any{"linkedPropertyId": "trap-home", "autopay": true, "paymentMethodRef": "account:checking"},
				},
			})
		}
		trapRaw := callCLIOp(trapDB, "property-summary", map[string]any{"asOf": "2026-06-15", "propertyId": "trap-home"})
		var trapRes planning.PropertySummaryResult
		if err := json.Unmarshal(trapRaw, &trapRes); err != nil {
			t.Fatal(err)
		}
		if trapRes.Properties[0].RecurringCostSummary.AnnualizedRecurringBillsUSD.String() != "800.08" ||
			trapRes.Properties[0].RecurringCostSummary.MonthlyEquivalentRecurringBillsUSD.String() != "66.67" {
			t.Fatalf("F-4 sum-then-divide = %+v, want 800.08 / 66.67", trapRes.Properties[0].RecurringCostSummary)
		}
		if trapRes.Properties[0].CostBasis.AdjustedBasisUSD.String() != "298000.00" {
			t.Fatalf("F-4 negative §1016 basis = %v, want 298000.00", trapRes.Properties[0].CostBasis.AdjustedBasisUSD)
		}
	})

	// =========================================================================
	// Case F-6: C1 Ownership Graph Parity with Native OtherAsset
	// =========================================================================
	t.Run("F6_OwnershipGraphOtherAssetParity", func(t *testing.T) {
		goDB := filepath.Join(c.dir, "f6-go.sqlite")
		cliDB := filepath.Join(c.dir, "f6-cli.sqlite")

		h, err := planning.Open(ctx, goDB)
		if err != nil {
			t.Fatal(err)
		}
		defer h.Close()

		entReq := planning.SaveHouseholdEntityRequest{
			EffectiveAt: "2026-06-01",
			Payload:     planning.HouseholdEntity{ID: "alex", Kind: planning.HouseholdEntityPerson, DisplayName: "Alex Rivera"},
		}
		if _, err := h.SaveHouseholdEntity(ctx, entReq); err != nil {
			t.Fatal(err)
		}
		callCLIOp(cliDB, "save-household-entity", entReq)

		val := planning.USDFromCents(25000_07)
		assetReq := planning.SaveOtherAssetRequest{
			EffectiveAt: "2026-06-01",
			Payload:     planning.OtherAsset{ID: "llc-1", Kind: planning.OtherAssetPrivateBusiness, Name: "Family LLC", ValuationUSD: &val, ValuedAsOf: "2026-06-01"},
		}
		if _, err := h.SaveOtherAsset(ctx, assetReq); err != nil {
			t.Fatal(err)
		}
		callCLIOp(cliDB, "save-other-asset", assetReq)

		// Step 1: Active OtherAsset without edge -> missing_ownership_edge.
		goAudit1, err := h.AuditHouseholdOwnership(ctx, planning.OwnershipAuditRequest{})
		if err != nil {
			t.Fatal(err)
		}
		cliAudit1 := callCLIOp(cliDB, "audit-ownership", map[string]any{})
		assertJSONEqual(t, "F-6 step1 Go vs CLI", goAudit1, cliAudit1)
		if len(goAudit1.Findings) != 1 || goAudit1.Findings[0].Code != planning.OwnershipFindingMissingEdge || goAudit1.Findings[0].Ref != "other:llc-1" {
			t.Fatalf("F-6 step1 findings = %+v", goAudit1.Findings)
		}

		// Step 2: Add verified 10000-bps C1 OwnershipEdge -> missing_ownership_edge resolves cleanly.
		edgeReq := planning.SaveOwnershipEdgeRequest{
			EffectiveAt: "2026-06-01",
			Payload: planning.OwnershipEdge{
				AssetRef:         "other:llc-1",
				CurrentTitling:   planning.OwnershipTitle{Kind: planning.OwnershipTitleIndividual, HolderRefs: []planning.AssetRef{"entity:alex"}},
				TargetTitling:    planning.OwnershipTitle{Kind: planning.OwnershipTitleIndividual, HolderRefs: []planning.AssetRef{"entity:alex"}},
				FundingStatus:    planning.OwnershipFundingIntentionallyOutside,
				Owners:           []planning.OwnershipShare{{EntityRef: "entity:alex", Bps: 10000}},
				Beneficiaries:    planning.BeneficiaryDesignations{Applicability: planning.BeneficiaryApplicabilityNotApplicable},
				TransferEvidence: planning.TransferEvidencePODTOD,
				VerifiedAsOf:     "2026-06-01",
			},
		}
		if _, err := h.SaveOwnershipEdge(ctx, edgeReq); err != nil {
			t.Fatal(err)
		}
		callCLIOp(cliDB, "save-ownership-edge", edgeReq)

		goAudit2, err := h.AuditHouseholdOwnership(ctx, planning.OwnershipAuditRequest{})
		if err != nil {
			t.Fatal(err)
		}
		cliAudit2 := callCLIOp(cliDB, "audit-ownership", map[string]any{})
		assertJSONEqual(t, "F-6 step2 Go vs CLI", goAudit2, cliAudit2)
		for _, f := range goAudit2.Findings {
			if f.Code == planning.OwnershipFindingMissingEdge || f.Code == planning.OwnershipFindingUnresolvedAsset {
				t.Fatalf("F-6 step2 unexpected edge finding: %+v", f)
			}
		}

		// Step 3: Archive llc-1 while edge stays active -> unresolved_asset.
		archReq := planning.ArchiveOtherAssetRequest{
			ID: "llc-1", EffectiveAt: "2026-06-15", ExpectedRevision: "1",
		}
		if _, err := h.ArchiveOtherAsset(ctx, archReq); err != nil {
			t.Fatal(err)
		}
		callCLIOp(cliDB, "archive-other-asset", archReq)

		goAudit3, err := h.AuditHouseholdOwnership(ctx, planning.OwnershipAuditRequest{})
		if err != nil {
			t.Fatal(err)
		}
		cliAudit3 := callCLIOp(cliDB, "audit-ownership", map[string]any{})
		assertJSONEqual(t, "F-6 step3 Go vs CLI", goAudit3, cliAudit3)
		foundUnresolved := false
		for _, f := range goAudit3.Findings {
			if f.Code == planning.OwnershipFindingUnresolvedAsset && f.Ref == "other:llc-1" {
				foundUnresolved = true
			}
		}
		if !foundUnresolved {
			t.Fatalf("F-6 step3 expected unresolved_asset for other:llc-1, got %+v", goAudit3.Findings)
		}

		// Verify read-only MCP returns identical audit-ownership and blocks save-other-asset with 0 DB mutation.
		beforeBytes, err := os.ReadFile(cliDB)
		if err != nil {
			t.Fatal(err)
		}
		mcpResps := runC3MCPSession(t, []string{"--db", cliDB, "mcp"},
			`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`,
			`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
			mcpCallOpRequest(2, "audit-ownership", map[string]any{}),
			mcpCallOpRequest(3, "save-other-asset", map[string]any{"effectiveAt": "2026-06-16", "payload": map[string]any{"id": "blocked", "kind": "boat", "name": "Blocked"}}),
		)
		resAudit, objAudit := decodeC3MCPToolResult(t, mcpResps[1])
		if resAudit.IsError {
			t.Fatalf("MCP audit-ownership failed: %+v", objAudit)
		}
		mcpAuditRaw, _ := json.Marshal(objAudit["result"])
		assertJSONEqual(t, "F-6 step3 Go vs MCP", goAudit3, mcpAuditRaw)

		resBlocked, objBlocked := decodeC3MCPToolResult(t, mcpResps[2])
		if !resBlocked.IsError || objBlocked["code"] != "write_not_permitted" {
			t.Fatalf("MCP blocked write = isError:%v %+v", resBlocked.IsError, objBlocked)
		}
		afterBytes, err := os.ReadFile(cliDB)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(beforeBytes, afterBytes) {
			t.Fatal("read-only MCP session mutated DB bytes")
		}
	})
}
