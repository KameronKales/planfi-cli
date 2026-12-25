package planning

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func mcIntPtr(v int) *int { return &v }

func mcUSDPtr(cents int64) *USD {
	u := USDFromCents(cents)
	return &u
}

func sampleMonthlyCloseGates() []MonthlyCloseGateResult {
	order := monthlyCloseCanonicalGateOrder()
	gates := make([]MonthlyCloseGateResult, MonthlyCloseGateCount)
	for i, code := range order {
		gates[i] = MonthlyCloseGateResult{
			Code:     code,
			Blocking: i < 4,
			Status:   MonthlyCloseGateStatusPass,
			Message:  code + " ok",
		}
	}
	return gates
}

func sampleMonthlyCloseBalanceSheet(asOf string) MonthlyCloseBalanceSheet {
	nativeCash := currencyAmount("USD", 1000000)
	return MonthlyCloseBalanceSheet{
		AsOf:             asOf,
		Currency:         "USD",
		Complete:         true,
		KnownAssets:      USDFromCents(1000000),
		KnownLiabilities: USDFromCents(0),
		KnownNetWorth:    USDFromCents(1000000),
		NetWorth:         KnownBalance(USDFromCents(1000000)),
		Cash: MonthlyCloseBalanceSheetSleeve{
			KnownTotal:   USDFromCents(1000000),
			Total:        KnownBalance(USDFromCents(1000000)),
			AccountCount: 1,
			MissingCount: 0,
			Complete:     true,
		},
		Investments: MonthlyCloseBalanceSheetSleeve{
			KnownTotal: USDFromCents(0),
			Total:      KnownBalance(USDFromCents(0)),
			Complete:   true,
		},
		Debt: MonthlyCloseBalanceSheetSleeve{
			KnownTotal: USDFromCents(0),
			Total:      KnownBalance(USDFromCents(0)),
			Complete:   true,
		},
		RealEstate: MonthlyCloseBalanceSheetSleeve{
			KnownTotal: USDFromCents(0),
			Total:      KnownBalance(USDFromCents(0)),
			Complete:   true,
		},
		OtherAssets: MonthlyCloseBalanceSheetSleeve{
			KnownTotal: USDFromCents(0),
			Total:      KnownBalance(USDFromCents(0)),
			Complete:   true,
		},
		Accounts: []MonthlyCloseBalanceSheetAccount{{
			Sleeve: BalanceSheetSleeveCash,
			Source: "budget-opening",
			ID:     "household-cash",
			Date:   asOf,
			Native: &nativeCash,
			Value:  KnownBalance(USDFromCents(1000000)),
		}},
		MissingValuationRefs: []string{},
	}
}

func sampleMonthlyClosePayload() MonthlyClose {
	digest := strings.Repeat("a", 64)
	return MonthlyClose{
		Month:          "2026-06",
		MonthStart:     "2026-06-01",
		MonthEnd:       "2026-06-30",
		ClosedAsOf:     "2026-07-02",
		SnapshotDigest: digest,
		DomainDigests: map[string]string{
			"bank":   strings.Repeat("b", 64),
			"budget": strings.Repeat("c", 64),
		},
		Gates:        sampleMonthlyCloseGates(),
		BalanceSheet: sampleMonthlyCloseBalanceSheet("2026-06-30"),
		SweepSummary: &MonthlyCloseSweepSummary{
			Readiness:            "ready",
			QuoteDate:            "2026-07-01",
			ThroughDate:          "2026-07-31",
			DestinationAccountID: "brok-1",
			ReserveFloor:         USDFromCents(500000),
			ShareBps:             10000,
			Surplus:              KnownBalance(USDFromCents(200000)),
			ProposedTransfer:     KnownBalance(USDFromCents(200000)),
			LimitingConstraint:   "household",
			MissingInputs:        []string{},
		},
		MandateSummary: &MonthlyCloseMandateSummary{
			AsOf:            "2026-06-30",
			MandateRevision: Revision("1"),
			OverallStatus:   MandateStatusPass,
			Complete:        true,
			Summary: MandateComplianceSummary{
				TotalRules: 5,
				PassCount:  5,
			},
		},
		ReviewSummary: &MonthlyCloseReviewSummary{
			Scenario:       "default",
			AsOf:           "2026-06-30",
			CashSource:     "budget",
			EngineVersion:  "test",
			NetWorth:       USDFromCents(1000000),
			LiquidNetWorth: USDFromCents(1000000),
			Cash:           USDFromCents(1000000),
			Stocks:         USDFromCents(0),
			Warnings:       []string{},
		},
		Notes: "June household close complete.",
	}
}

func TestMonthlyCloseTypesConstants(t *testing.T) {
	t.Parallel()

	if MonthlyCloseSchemaVersion != 1 {
		t.Fatalf("MonthlyCloseSchemaVersion = %d, want 1", MonthlyCloseSchemaVersion)
	}
	if monthlyCloseCollection != "v1/monthlyclose" {
		t.Fatalf("monthlyCloseCollection = %q, want v1/monthlyclose", monthlyCloseCollection)
	}
	if monthlyCloseRevisionCollection != "v1/monthlycloserev" {
		t.Fatalf("monthlyCloseRevisionCollection = %q, want v1/monthlycloserev", monthlyCloseRevisionCollection)
	}

	for _, status := range []string{
		MonthlyCloseStatusOpen,
		MonthlyCloseStatusNeedsReconciliation,
		MonthlyCloseStatusReady,
		MonthlyCloseStatusClosed,
	} {
		if !IsValidMonthlyCloseStatus(status) {
			t.Fatalf("expected status %q valid", status)
		}
	}
	if IsValidMonthlyCloseStatus("unknown") {
		t.Fatal("expected unknown status invalid")
	}

	wantOrder := [MonthlyCloseGateCount]string{
		MonthlyCloseGateBudgetClose,
		MonthlyCloseGateBankReconciliation,
		MonthlyCloseGateCardStatements,
		MonthlyCloseGateQuoteFreshness,
		MonthlyCloseGateSweepReview,
		MonthlyCloseGateMandateCompliance,
	}
	if MonthlyCloseGateCount != 6 {
		t.Fatalf("MonthlyCloseGateCount = %d, want 6", MonthlyCloseGateCount)
	}
	if MonthlyCloseGateCountWithCompleteness != 7 {
		t.Fatalf("MonthlyCloseGateCountWithCompleteness = %d, want 7", MonthlyCloseGateCountWithCompleteness)
	}
	if got := monthlyCloseCanonicalGateOrder(); got != wantOrder {
		t.Fatalf("gate order = %v, want %v", got, wantOrder)
	}
	for _, code := range wantOrder {
		if !IsValidMonthlyCloseGateCode(code) {
			t.Fatalf("expected gate code %q valid", code)
		}
	}
	if !IsValidMonthlyCloseGateCode(MonthlyCloseGateFinancialCompleteness) {
		t.Fatalf("expected gate code %q valid", MonthlyCloseGateFinancialCompleteness)
	}
	if IsValidMonthlyCloseGateCode("other") {
		t.Fatal("expected invalid gate code")
	}

	for _, gs := range []string{
		MonthlyCloseGateStatusPass,
		MonthlyCloseGateStatusFail,
		MonthlyCloseGateStatusWarn,
		MonthlyCloseGateStatusNotApplicable,
	} {
		if !IsValidMonthlyCloseGateStatus(gs) {
			t.Fatalf("expected gate status %q valid", gs)
		}
	}
	if IsValidMonthlyCloseGateStatus("error") {
		t.Fatal("expected invalid gate status")
	}

	for _, sl := range []string{
		BalanceSheetSleeveCash,
		BalanceSheetSleeveInvestments,
		BalanceSheetSleeveDebt,
		BalanceSheetSleeveRealEstate,
		BalanceSheetSleeveOtherAssets,
	} {
		if !IsValidBalanceSheetSleeve(sl) {
			t.Fatalf("expected sleeve %q valid", sl)
		}
	}
	if IsValidBalanceSheetSleeve("crypto") {
		t.Fatal("expected invalid sleeve")
	}
}

func TestMonthlyCloseTypesStatusRequestValidation(t *testing.T) {
	t.Parallel()

	t.Run("valid round-trip and defaults", func(t *testing.T) {
		minReq := MonthlyCloseStatusRequest{
			Month: "2026-06",
			AsOf:  "2026-07-02",
		}
		if err := minReq.Validate(); err != nil {
			t.Fatalf("Validate(min): %v", err)
		}
		if got := minReq.EffectiveQuoteMaxAgeDays(); got != 7 {
			t.Fatalf("EffectiveQuoteMaxAgeDays = %d, want 7", got)
		}
		if got := minReq.EffectiveSweepShareBps(); got != 10000 {
			t.Fatalf("EffectiveSweepShareBps = %d, want 10000", got)
		}
		through, err := minReq.EffectiveSweepThroughDate()
		if err != nil || through != "2026-07-31" {
			t.Fatalf("EffectiveSweepThroughDate = (%q, %v), want 2026-07-31", through, err)
		}

		fullReq := MonthlyCloseStatusRequest{
			Month:           "2026-06",
			AsOf:            "2026-07-02",
			QuoteMaxAgeDays: mcIntPtr(0),
			Scenario:        "default",
			RealEstateMarketValues: map[string]USD{
				"home-1": USDFromCents(40000000),
				"lot-0":  USDFromCents(0),
			},
			SweepThroughDate:  "2026-08-15",
			SweepAccountID:    "brok-1",
			SweepReserveFloor: mcUSDPtr(0),
			SweepShareBps:     mcIntPtr(0),
			SymbolPrices: map[string]UnitPrice{
				"vti": mustUnitPrice(t, "250.00"),
			},
			EmployerSymbols:           []string{"acme"},
			ExcludeDiversifiedSymbols: []string{"vti"},
		}
		raw, err := json.Marshal(fullReq)
		if err != nil {
			t.Fatalf("Marshal: %v", err)
		}
		var decoded MonthlyCloseStatusRequest
		if err := json.Unmarshal(raw, &decoded); err != nil {
			t.Fatalf("Unmarshal: %v", err)
		}
		if decoded.EffectiveQuoteMaxAgeDays() != 0 {
			t.Fatalf("QuoteMaxAgeDays = %d, want 0", decoded.EffectiveQuoteMaxAgeDays())
		}
		if decoded.EffectiveSweepShareBps() != 0 {
			t.Fatalf("SweepShareBps = %d, want 0", decoded.EffectiveSweepShareBps())
		}
		if decoded.RealEstateMarketValues["lot-0"].Cents() != 0 {
			t.Fatalf("expected known $0.00 market value preserved")
		}
		if _, ok := decoded.SymbolPrices["VTI"]; !ok {
			t.Fatalf("expected normalized uppercase symbol VTI, got %v", decoded.SymbolPrices)
		}
	})

	t.Run("strict JSON and bounds rejection", func(t *testing.T) {
		cases := []struct {
			name        string
			raw         string
			wantPointer string
		}{
			{
				name:        "unknown field",
				raw:         `{"month":"2026-06","asOf":"2026-07-02","extra":true}`,
				wantPointer: "/extra",
			},
			{
				name:        "null optional field",
				raw:         `{"month":"2026-06","asOf":"2026-07-02","quoteMaxAgeDays":null}`,
				wantPointer: "/quoteMaxAgeDays",
			},
			{
				name:        "duplicate top-level key",
				raw:         `{"month":"2026-06","month":"2026-06","asOf":"2026-07-02"}`,
				wantPointer: "/month",
			},
			{
				name:        "duplicate map key",
				raw:         `{"month":"2026-06","asOf":"2026-07-02","realEstateMarketValues":{"home-1":{"currency":"USD","amount":"100.00"},"home-1":{"currency":"USD","amount":"200.00"}}}`,
				wantPointer: "/realEstateMarketValues/home-1",
			},
			{
				name:        "null map value",
				raw:         `{"month":"2026-06","asOf":"2026-07-02","realEstateMarketValues":{"home-1":null}}`,
				wantPointer: "/realEstateMarketValues/home-1",
			},
			{
				name:        "null slice element",
				raw:         `{"month":"2026-06","asOf":"2026-07-02","employerSymbols":["ACME",null]}`,
				wantPointer: "/employerSymbols/1",
			},
			{
				name:        "missing required month",
				raw:         `{"asOf":"2026-07-02"}`,
				wantPointer: "/month",
			},
			{
				name:        "invalid month format",
				raw:         `{"month":"2026-13","asOf":"2026-07-02"}`,
				wantPointer: "/month",
			},
			{
				name:        "month out of year range",
				raw:         `{"month":"1899-12","asOf":"2026-07-02"}`,
				wantPointer: "/month",
			},
			{
				name:        "invalid asOf calendar date",
				raw:         `{"month":"2026-06","asOf":"2026-02-29"}`,
				wantPointer: "/asOf",
			},
			{
				name:        "quoteMaxAgeDays negative",
				raw:         `{"month":"2026-06","asOf":"2026-07-02","quoteMaxAgeDays":-1}`,
				wantPointer: "/quoteMaxAgeDays",
			},
			{
				name:        "quoteMaxAgeDays above 90",
				raw:         `{"month":"2026-06","asOf":"2026-07-02","quoteMaxAgeDays":91}`,
				wantPointer: "/quoteMaxAgeDays",
			},
			{
				name:        "sweepShareBps negative",
				raw:         `{"month":"2026-06","asOf":"2026-07-02","sweepShareBps":-1}`,
				wantPointer: "/sweepShareBps",
			},
			{
				name:        "sweepShareBps above 10000",
				raw:         `{"month":"2026-06","asOf":"2026-07-02","sweepShareBps":10001}`,
				wantPointer: "/sweepShareBps",
			},
			{
				name:        "negative sweepReserveFloor",
				raw:         `{"month":"2026-06","asOf":"2026-07-02","sweepReserveFloor":{"currency":"USD","amount":"-0.01"}}`,
				wantPointer: "/sweepReserveFloor",
			},
			{
				name:        "negative realEstateMarketValues",
				raw:         `{"month":"2026-06","asOf":"2026-07-02","realEstateMarketValues":{"home-1":{"currency":"USD","amount":"-1.00"}}}`,
				wantPointer: "/realEstateMarketValues/home-1",
			},
			{
				name:        "invalid sweepThroughDate",
				raw:         `{"month":"2026-06","asOf":"2026-07-02","sweepThroughDate":"2026-02-30"}`,
				wantPointer: "/sweepThroughDate",
			},
			{
				name:        "explicit blank scenario",
				raw:         `{"month":"2026-06","asOf":"2026-07-02","scenario":""}`,
				wantPointer: "/scenario",
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				var req MonthlyCloseStatusRequest
				err := json.Unmarshal([]byte(tc.raw), &req)
				if err == nil {
					t.Fatalf("expected error for %s, got nil", tc.name)
				}
				if !errors.Is(err, ErrInvalidInput) {
					t.Fatalf("expected ErrInvalidInput, got %v", err)
				}
				ptr, ok := InputPointer(err)
				if !ok || ptr != tc.wantPointer {
					t.Fatalf("InputPointer = (%q, %t), want %q (err: %v)", ptr, ok, tc.wantPointer, err)
				}
			})
		}
	})
}

func TestMonthlyCloseTypesCloseMonthRequestValidation(t *testing.T) {
	t.Parallel()

	t.Run("valid round-trip and notes boundary", func(t *testing.T) {
		exact2048 := strings.Repeat("a", MonthlyCloseMaxNotesBytes)
		req := CloseMonthRequest{
			Month:           "2026-06",
			AsOf:            "2026-07-02",
			QuoteMaxAgeDays: mcIntPtr(90),
			SweepShareBps:   mcIntPtr(10000),
			Notes:           exact2048,
			ActorEntityID:   "spouse-a",
			SourceDocID:     "doc-june-close",
			ProposalID:      "prop-1",
		}
		raw, err := json.Marshal(req)
		if err != nil {
			t.Fatalf("Marshal: %v", err)
		}
		var decoded CloseMonthRequest
		if err := json.Unmarshal(raw, &decoded); err != nil {
			t.Fatalf("Unmarshal(2048-byte notes): %v", err)
		}
		if decoded.Notes != exact2048 {
			t.Fatalf("notes length = %d, want %d", len(decoded.Notes), MonthlyCloseMaxNotesBytes)
		}
		sr := decoded.StatusRequest()
		if sr.Month != "2026-06" || sr.EffectiveQuoteMaxAgeDays() != 90 || sr.EffectiveSweepShareBps() != 10000 {
			t.Fatalf("unexpected StatusRequest projection: %+v", sr)
		}

		// Trimmed notes
		var trimmed CloseMonthRequest
		if err := json.Unmarshal([]byte(`{"month":"2026-06","asOf":"2026-07-02","notes":"  closed cleanly\n"}`), &trimmed); err != nil {
			t.Fatalf("Unmarshal(trimmed): %v", err)
		}
		if trimmed.Notes != "closed cleanly" {
			t.Fatalf("Notes = %q, want %q", trimmed.Notes, "closed cleanly")
		}
	})

	t.Run("rejects oversized notes, secret material, and bad provenance", func(t *testing.T) {
		cases := []struct {
			name        string
			raw         string
			wantPointer string
			secretToken string
		}{
			{
				name:        "notes exceeds 2048 bytes",
				raw:         `{"month":"2026-06","asOf":"2026-07-02","notes":"` + strings.Repeat("x", MonthlyCloseMaxNotesBytes+1) + `"}`,
				wantPointer: "/notes",
			},
			{
				name:        "notes with control character",
				raw:         `{"month":"2026-06","asOf":"2026-07-02","notes":"bad\u0007bell"}`,
				wantPointer: "/notes",
			},
			{
				name:        "notes with PEM private key",
				raw:         `{"month":"2026-06","asOf":"2026-07-02","notes":"-----BEGIN PRIVATE KEY----- secret"}`,
				wantPointer: "/notes",
				secretToken: "BEGIN PRIVATE KEY",
			},
			{
				name:        "notes with BIP-39 12-word seed phrase",
				raw:         `{"month":"2026-06","asOf":"2026-07-02","notes":"abandon ability able about above absent absorb abstract absurd abuse access accident"}`,
				wantPointer: "/notes",
				secretToken: "abandon",
			},
			{
				name:        "notes with explicit mnemonic label",
				raw:         `{"month":"2026-06","asOf":"2026-07-02","notes":"mnemonic: stored in safe"}`,
				wantPointer: "/notes",
				secretToken: "stored in safe",
			},
			{
				name:        "notes with 256-bit hex key",
				raw:         `{"month":"2026-06","asOf":"2026-07-02","notes":"key 0x` + strings.Repeat("ab", 32) + `"}`,
				wantPointer: "/notes",
				secretToken: strings.Repeat("ab", 32),
			},
			{
				name:        "null notes",
				raw:         `{"month":"2026-06","asOf":"2026-07-02","notes":null}`,
				wantPointer: "/notes",
			},
			{
				name:        "blank actorEntityId",
				raw:         `{"month":"2026-06","asOf":"2026-07-02","actorEntityId":"  "}`,
				wantPointer: "/actorEntityId",
			},
			{
				name:        "null sourceDocId",
				raw:         `{"month":"2026-06","asOf":"2026-07-02","sourceDocId":null}`,
				wantPointer: "/sourceDocId",
			},
			{
				name:        "unknown field on CloseMonthRequest",
				raw:         `{"month":"2026-06","asOf":"2026-07-02","force":true}`,
				wantPointer: "/force",
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				var req CloseMonthRequest
				err := json.Unmarshal([]byte(tc.raw), &req)
				if err == nil {
					t.Fatalf("expected error for %s", tc.name)
				}
				if !errors.Is(err, ErrInvalidInput) {
					t.Fatalf("expected ErrInvalidInput, got %v", err)
				}
				ptr, ok := InputPointer(err)
				if !ok || ptr != tc.wantPointer {
					t.Fatalf("InputPointer = (%q, %t), want %q (err: %v)", ptr, ok, tc.wantPointer, err)
				}
				if tc.secretToken != "" && strings.Contains(err.Error(), tc.secretToken) {
					t.Fatalf("error leaked secret token %q: %v", tc.secretToken, err)
				}
			})
		}
	})
}

func TestMonthlyCloseTypesPayloadAndResultRoundTrip(t *testing.T) {
	t.Parallel()

	payload := sampleMonthlyClosePayload()
	rawPayload, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("Marshal(MonthlyClose): %v", err)
	}
	var decodedPayload MonthlyClose
	if err := json.Unmarshal(rawPayload, &decodedPayload); err != nil {
		t.Fatalf("Unmarshal(MonthlyClose): %v", err)
	}
	if decodedPayload.Month != "2026-06" || decodedPayload.BalanceSheet.KnownNetWorth.Cents() != 1000000 {
		t.Fatalf("unexpected decoded MonthlyClose: %+v", decodedPayload)
	}

	// Verify VersionedEnvelope[MonthlyClose] encode/decode round-trip.
	env := VersionedEnvelope[MonthlyClose]{
		SchemaVersion: MonthlyCloseSchemaVersion,
		Revision:      Revision("1"),
		Status:        EnvelopeStatusActive,
		EffectiveAt:   "2026-06-30",
		RecordedAt:    "2026-07-02T12:00:00Z",
		ActorEntityID: "spouse-a",
		Payload:       payload,
	}
	envBytes, err := EncodeEnvelope(env)
	if err != nil {
		t.Fatalf("EncodeEnvelope: %v", err)
	}
	decodedEnv, err := DecodeVersioned[MonthlyClose](envBytes, MonthlyCloseSchemaVersion, nil)
	if err != nil {
		t.Fatalf("DecodeVersioned: %v", err)
	}
	if decodedEnv.Payload.Month != "2026-06" || decodedEnv.EffectiveAt != "2026-06-30" {
		t.Fatalf("unexpected decoded envelope: %+v", decodedEnv)
	}

	// Verify MonthlyCloseStatusResult JSON round-trip.
	statusRes := MonthlyCloseStatusResult{
		Month:                    "2026-06",
		MonthStart:               "2026-06-01",
		MonthEnd:                 "2026-06-30",
		AsOf:                     "2026-07-02",
		Status:                   MonthlyCloseStatusClosed,
		CanClose:                 false,
		Blockers:                 []string{},
		Gates:                    sampleMonthlyCloseGates(),
		BalanceSheet:             sampleMonthlyCloseBalanceSheet("2026-06-30"),
		SweepSummary:             payload.SweepSummary,
		MandateSummary:           payload.MandateSummary,
		ReviewSummary:            payload.ReviewSummary,
		ClosedRecord:             &decodedEnv,
		RecentClosedMonths:       []string{"2026-06"},
		CurrentSnapshotDigest:    strings.Repeat("a", 64),
		ChangedSinceClose:        false,
		ChangedDomainsSinceClose: []string{},
	}
	rawStatus, err := json.Marshal(statusRes)
	if err != nil {
		t.Fatalf("Marshal(StatusResult): %v", err)
	}
	var decodedStatus MonthlyCloseStatusResult
	if err := json.Unmarshal(rawStatus, &decodedStatus); err != nil {
		t.Fatalf("Unmarshal(StatusResult): %v", err)
	}
	if decodedStatus.Status != MonthlyCloseStatusClosed || decodedStatus.ClosedRecord == nil {
		t.Fatalf("unexpected decoded status result: %+v", decodedStatus)
	}

	// Reject malformed MonthlyClose payload (closedAsOf < monthEnd, bad digest, wrong gate order).
	badClose := payload
	badClose.ClosedAsOf = "2026-06-29"
	if err := badClose.Validate(); err == nil {
		t.Fatal("expected error when closedAsOf < monthEnd")
	} else if ptr, _ := InputPointer(err); ptr != "/closedAsOf" {
		t.Fatalf("pointer = %q, want /closedAsOf", ptr)
	}

	badDigest := payload
	badDigest.SnapshotDigest = "not-a-sha256"
	if err := badDigest.Validate(); err == nil {
		t.Fatal("expected error for invalid snapshotDigest")
	} else if ptr, _ := InputPointer(err); ptr != "/snapshotDigest" {
		t.Fatalf("pointer = %q, want /snapshotDigest", ptr)
	}

	badGates := payload
	badGates.Gates = sampleMonthlyCloseGates()
	badGates.Gates[0].Code, badGates.Gates[1].Code = badGates.Gates[1].Code, badGates.Gates[0].Code
	if err := badGates.Validate(); err == nil {
		t.Fatal("expected error for out-of-order gates")
	} else if ptr, _ := InputPointer(err); ptr != "/gates/0/code" {
		t.Fatalf("pointer = %q, want /gates/0/code", ptr)
	}

	badBlocking := payload
	badBlocking.Gates = sampleMonthlyCloseGates()
	badBlocking.Gates[4].Blocking = true // sweep_review must be non-blocking
	if err := badBlocking.Validate(); err == nil {
		t.Fatal("expected error when non-blocking gate marked blocking")
	} else if ptr, _ := InputPointer(err); ptr != "/gates/4/blocking" {
		t.Fatalf("pointer = %q, want /gates/4/blocking", ptr)
	}

	// Reject balance sheet identity and sleeve mismatches.
	badIdentity := sampleMonthlyCloseBalanceSheet("2026-06-30")
	badIdentity.KnownNetWorth = USDFromCents(999999)
	badIdentity.NetWorth = KnownBalance(USDFromCents(999999))
	if err := badIdentity.Validate(); err == nil {
		t.Fatal("expected error when knownNetWorth != knownAssets - knownLiabilities")
	} else if ptr, _ := InputPointer(err); ptr != "/knownNetWorth" {
		t.Fatalf("pointer = %q, want /knownNetWorth", ptr)
	}

	negAssets := sampleMonthlyCloseBalanceSheet("2026-06-30")
	negAssets.KnownAssets = USDFromCents(-100)
	if err := negAssets.Validate(); err == nil {
		t.Fatal("expected error for negative knownAssets")
	} else if ptr, _ := InputPointer(err); ptr != "/knownAssets" {
		t.Fatalf("pointer = %q, want /knownAssets", ptr)
	}

	badSleeve := sampleMonthlyCloseBalanceSheet("2026-06-30")
	badSleeve.Cash.MissingCount = 1 // inconsistent with Complete == true
	if err := badSleeve.Validate(); err == nil {
		t.Fatal("expected error for inconsistent sleeve completeness")
	} else if ptr, _ := InputPointer(err); ptr != "/cash/complete" {
		t.Fatalf("pointer = %q, want /cash/complete", ptr)
	}

	// Reject inconsistent MonthlyCloseStatusResult canClose / closedRecord combinations.
	badCanClose := statusRes
	badCanClose.CanClose = true // status is "closed", not "ready"
	rawBadCanClose, err := json.Marshal(badCanClose)
	if err != nil {
		t.Fatalf("Marshal(badCanClose): %v", err)
	}
	var outBadStatus MonthlyCloseStatusResult
	if err := json.Unmarshal(rawBadCanClose, &outBadStatus); err == nil {
		t.Fatal("expected error when canClose=true on closed status")
	} else if ptr, _ := InputPointer(err); ptr != "/canClose" {
		t.Fatalf("pointer = %q, want /canClose", ptr)
	}

	missingClosedRec := statusRes
	missingClosedRec.ClosedRecord = nil // status is "closed"
	rawMissingClosed, err := json.Marshal(missingClosedRec)
	if err != nil {
		t.Fatalf("Marshal(missingClosedRec): %v", err)
	}
	if err := json.Unmarshal(rawMissingClosed, &outBadStatus); err == nil {
		t.Fatal("expected error when closedRecord missing on closed status")
	} else if ptr, _ := InputPointer(err); ptr != "/closedRecord" {
		t.Fatalf("pointer = %q, want /closedRecord", ptr)
	}
}

func mcBoolPtr(v bool) *bool { return &v }

func sampleMonthlyClose7Gates(blocking bool, status string) []MonthlyCloseGateResult {
	gates := sampleMonthlyCloseGates()
	gates = append(gates, MonthlyCloseGateResult{
		Code:     MonthlyCloseGateFinancialCompleteness,
		Blocking: blocking,
		Status:   status,
		Message:  "financial_completeness " + status,
	})
	return gates
}

func sampleMonthlyCloseCompletenessSummary() *MonthlyCloseCompletenessSummary {
	return &MonthlyCloseCompletenessSummary{
		Period:              DateRange{From: "2026-06-01", Through: "2026-06-30"},
		AsOf:                "2026-07-02",
		Status:              CompletenessStatusCompleteReconciled,
		CloseReady:          true,
		StrictReconciled:    true,
		OpenBlockingCount:   0,
		AuthorizedCount:     0,
		PendingSettlements:  0,
		MissingCoverageRefs: []SourceTargetRef{},
	}
}

func TestMonthlyCloseTypesCompletenessFieldsAndValidation(t *testing.T) {
	t.Parallel()

	t.Run("request defaults, round-trip, canonicalization, and StatusRequest projection", func(t *testing.T) {
		minStatus := MonthlyCloseStatusRequest{Month: "2026-06", AsOf: "2026-07-02"}
		if !minStatus.EffectiveAllowAuthorizedExceptions() {
			t.Fatal("default EffectiveAllowAuthorizedExceptions = false, want true")
		}
		minClose := CloseMonthRequest{Month: "2026-06", AsOf: "2026-07-02"}
		if !minClose.EffectiveAllowAuthorizedExceptions() {
			t.Fatal("default CloseMonthRequest.EffectiveAllowAuthorizedExceptions = false, want true")
		}

		req := CloseMonthRequest{
			Month:                        "2026-06",
			AsOf:                         "2026-07-02",
			IncludeCompleteness:          true,
			RequireFinancialCompleteness: true,
			AllowAuthorizedExceptions:    mcBoolPtr(false),
			CompletenessExcludedTargets: []SourceTargetRef{
				"loan:mortgage",
				"bank:checking",
				"bank:checking",
			},
			CompletenessExcludedDomains: []string{
				CompletenessDomainBudget,
				CompletenessDomainCheckingSavings,
				CompletenessDomainBudget,
			},
		}
		raw, err := json.Marshal(req)
		if err != nil {
			t.Fatalf("Marshal(CloseMonthRequest): %v", err)
		}
		var decoded CloseMonthRequest
		if err := json.Unmarshal(raw, &decoded); err != nil {
			t.Fatalf("Unmarshal(CloseMonthRequest): %v", err)
		}
		if !decoded.IncludeCompleteness || !decoded.RequireFinancialCompleteness {
			t.Fatalf("expected completeness booleans preserved: %+v", decoded)
		}
		if decoded.EffectiveAllowAuthorizedExceptions() {
			t.Fatal("EffectiveAllowAuthorizedExceptions = true, want false")
		}
		if len(decoded.CompletenessExcludedTargets) != 2 ||
			decoded.CompletenessExcludedTargets[0] != "bank:checking" ||
			decoded.CompletenessExcludedTargets[1] != "loan:mortgage" {
			t.Fatalf("CompletenessExcludedTargets = %v, want [bank:checking loan:mortgage]", decoded.CompletenessExcludedTargets)
		}
		if len(decoded.CompletenessExcludedDomains) != 2 ||
			decoded.CompletenessExcludedDomains[0] != CompletenessDomainCheckingSavings ||
			decoded.CompletenessExcludedDomains[1] != CompletenessDomainBudget {
			t.Fatalf("CompletenessExcludedDomains = %v, want [checking_savings budget]", decoded.CompletenessExcludedDomains)
		}

		sr := decoded.StatusRequest()
		if !sr.IncludeCompleteness || !sr.RequireFinancialCompleteness || sr.EffectiveAllowAuthorizedExceptions() {
			t.Fatalf("StatusRequest did not preserve completeness flags: %+v", sr)
		}
		if len(sr.CompletenessExcludedTargets) != 2 || len(sr.CompletenessExcludedDomains) != 2 {
			t.Fatalf("StatusRequest did not preserve completeness exclusions: %+v", sr)
		}
	})

	t.Run("rejects invalid completeness request fields with RFC 6901 pointers", func(t *testing.T) {
		cases := []struct {
			name        string
			raw         string
			wantPointer string
		}{
			{
				name:        "null includeCompleteness",
				raw:         `{"month":"2026-06","asOf":"2026-07-02","includeCompleteness":null}`,
				wantPointer: "/includeCompleteness",
			},
			{
				name:        "null requireFinancialCompleteness",
				raw:         `{"month":"2026-06","asOf":"2026-07-02","requireFinancialCompleteness":null}`,
				wantPointer: "/requireFinancialCompleteness",
			},
			{
				name:        "null allowAuthorizedExceptions",
				raw:         `{"month":"2026-06","asOf":"2026-07-02","allowAuthorizedExceptions":null}`,
				wantPointer: "/allowAuthorizedExceptions",
			},
			{
				name:        "null completenessExcludedTargets element",
				raw:         `{"month":"2026-06","asOf":"2026-07-02","completenessExcludedTargets":["bank:checking",null]}`,
				wantPointer: "/completenessExcludedTargets/1",
			},
			{
				name:        "invalid target ref in completenessExcludedTargets",
				raw:         `{"month":"2026-06","asOf":"2026-07-02","completenessExcludedTargets":["invalid-ref"]}`,
				wantPointer: "/completenessExcludedTargets/0",
			},
			{
				name:        "invalid domain in completenessExcludedDomains",
				raw:         `{"month":"2026-06","asOf":"2026-07-02","completenessExcludedDomains":["crypto"]}`,
				wantPointer: "/completenessExcludedDomains/0",
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				var statusReq MonthlyCloseStatusRequest
				if err := json.Unmarshal([]byte(tc.raw), &statusReq); err == nil {
					t.Fatalf("MonthlyCloseStatusRequest: expected error for %s", tc.name)
				} else if ptr, ok := InputPointer(err); !ok || ptr != tc.wantPointer {
					t.Fatalf("MonthlyCloseStatusRequest pointer = (%q, %v), want %q (err: %v)", ptr, ok, tc.wantPointer, err)
				}

				var closeReq CloseMonthRequest
				if err := json.Unmarshal([]byte(tc.raw), &closeReq); err == nil {
					t.Fatalf("CloseMonthRequest: expected error for %s", tc.name)
				} else if ptr, ok := InputPointer(err); !ok || ptr != tc.wantPointer {
					t.Fatalf("CloseMonthRequest pointer = (%q, %v), want %q (err: %v)", ptr, ok, tc.wantPointer, err)
				}
			})
		}
	})

	t.Run("persisted legacy 6-gate v1 and opt-in 7-gate v1 MonthlyClose envelopes", func(t *testing.T) {
		// Persisted legacy 6-gate v1 MonthlyClose without completenessSummary decodes unchanged.
		legacy := sampleMonthlyClosePayload()
		legacyEnv := VersionedEnvelope[MonthlyClose]{
			SchemaVersion: MonthlyCloseSchemaVersion,
			Revision:      Revision("1"),
			Status:        EnvelopeStatusActive,
			EffectiveAt:   "2026-06-30",
			RecordedAt:    "2026-07-02T12:00:00Z",
			Payload:       legacy,
		}
		legacyBytes, err := EncodeEnvelope(legacyEnv)
		if err != nil {
			t.Fatalf("EncodeEnvelope(legacy): %v", err)
		}
		if strings.Contains(string(legacyBytes), "completenessSummary") {
			t.Fatalf("legacy 6-gate envelope unexpectedly contains completenessSummary: %s", string(legacyBytes))
		}
		decodedLegacy, err := DecodeVersioned[MonthlyClose](legacyBytes, MonthlyCloseSchemaVersion, nil)
		if err != nil {
			t.Fatalf("DecodeVersioned(legacy 6-gate): %v", err)
		}
		if len(decodedLegacy.Payload.Gates) != 6 || decodedLegacy.Payload.CompletenessSummary != nil {
			t.Fatalf("unexpected legacy decoded payload: gates=%d summary=%+v", len(decodedLegacy.Payload.Gates), decodedLegacy.Payload.CompletenessSummary)
		}

		// Opt-in 7-gate v1 MonthlyClose with CompletenessSummary (both blocking=true and blocking=false).
		for _, tc := range []struct {
			name     string
			blocking bool
			status   string
		}{
			{"blocking pass", true, MonthlyCloseGateStatusPass},
			{"advisory warn", false, MonthlyCloseGateStatusWarn},
		} {
			t.Run(tc.name, func(t *testing.T) {
				payload7 := sampleMonthlyClosePayload()
				payload7.Gates = sampleMonthlyClose7Gates(tc.blocking, tc.status)
				payload7.CompletenessSummary = sampleMonthlyCloseCompletenessSummary()
				env7 := VersionedEnvelope[MonthlyClose]{
					SchemaVersion: MonthlyCloseSchemaVersion,
					Revision:      Revision("1"),
					Status:        EnvelopeStatusActive,
					EffectiveAt:   "2026-06-30",
					RecordedAt:    "2026-07-02T12:00:00Z",
					Payload:       payload7,
				}
				raw7, err := EncodeEnvelope(env7)
				if err != nil {
					t.Fatalf("EncodeEnvelope(7-gate): %v", err)
				}
				decoded7, err := DecodeVersioned[MonthlyClose](raw7, MonthlyCloseSchemaVersion, nil)
				if err != nil {
					t.Fatalf("DecodeVersioned(7-gate): %v", err)
				}
				if len(decoded7.Payload.Gates) != 7 || decoded7.Payload.Gates[6].Code != MonthlyCloseGateFinancialCompleteness {
					t.Fatalf("unexpected 7-gate payload: %+v", decoded7.Payload.Gates)
				}
				if decoded7.Payload.CompletenessSummary == nil || decoded7.Payload.CompletenessSummary.Status != CompletenessStatusCompleteReconciled {
					t.Fatalf("unexpected completenessSummary: %+v", decoded7.Payload.CompletenessSummary)
				}

				statusRes := MonthlyCloseStatusResult{
					Month:                    "2026-06",
					MonthStart:               "2026-06-01",
					MonthEnd:                 "2026-06-30",
					AsOf:                     "2026-07-02",
					Status:                   MonthlyCloseStatusClosed,
					CanClose:                 false,
					Blockers:                 []string{},
					Gates:                    decoded7.Payload.Gates,
					BalanceSheet:             decoded7.Payload.BalanceSheet,
					CompletenessSummary:      decoded7.Payload.CompletenessSummary,
					ClosedRecord:             &decoded7,
					RecentClosedMonths:       []string{"2026-06"},
					CurrentSnapshotDigest:    strings.Repeat("a", 64),
					ChangedSinceClose:        false,
					ChangedDomainsSinceClose: []string{},
				}
				rawRes, err := json.Marshal(statusRes)
				if err != nil {
					t.Fatalf("Marshal(StatusResult 7-gate): %v", err)
				}
				var decodedRes MonthlyCloseStatusResult
				if err := json.Unmarshal(rawRes, &decodedRes); err != nil {
					t.Fatalf("Unmarshal(StatusResult 7-gate): %v", err)
				}
				if len(decodedRes.Gates) != 7 || decodedRes.CompletenessSummary == nil {
					t.Fatalf("unexpected decoded 7-gate StatusResult: %+v", decodedRes)
				}
			})
		}

		// Reject invalid gate counts and wrong 7th gate code.
		bad5 := sampleMonthlyClosePayload()
		bad5.Gates = sampleMonthlyCloseGates()[:5]
		if err := bad5.Validate(); err == nil {
			t.Fatal("expected error for 5 gates")
		} else if ptr, _ := InputPointer(err); ptr != "/gates" {
			t.Fatalf("pointer = %q, want /gates", ptr)
		}

		bad8 := sampleMonthlyClosePayload()
		bad8.Gates = append(sampleMonthlyClose7Gates(true, MonthlyCloseGateStatusPass), MonthlyCloseGateResult{
			Code:     MonthlyCloseGateFinancialCompleteness,
			Blocking: true,
			Status:   MonthlyCloseGateStatusPass,
			Message:  "duplicate",
		})
		if err := bad8.Validate(); err == nil {
			t.Fatal("expected error for 8 gates")
		} else if ptr, _ := InputPointer(err); ptr != "/gates" {
			t.Fatalf("pointer = %q, want /gates", ptr)
		}

		bad7Code := sampleMonthlyClosePayload()
		bad7Code.Gates = sampleMonthlyClose7Gates(true, MonthlyCloseGateStatusPass)
		bad7Code.Gates[6].Code = MonthlyCloseGateBudgetClose
		if err := bad7Code.Validate(); err == nil {
			t.Fatal("expected error for wrong code at index 6")
		} else if ptr, _ := InputPointer(err); ptr != "/gates/6/code" {
			t.Fatalf("pointer = %q, want /gates/6/code", ptr)
		}
	})

	t.Run("MonthlyCloseCompletenessSummary strict validation", func(t *testing.T) {
		badCases := []struct {
			name        string
			mutate      func(*MonthlyCloseCompletenessSummary)
			wantPointer string
		}{
			{
				name:        "invalid status",
				mutate:      func(s *MonthlyCloseCompletenessSummary) { s.Status = "unknown" },
				wantPointer: "/status",
			},
			{
				name:        "mismatched closeReady",
				mutate:      func(s *MonthlyCloseCompletenessSummary) { s.CloseReady = false },
				wantPointer: "/closeReady",
			},
			{
				name:        "mismatched strictReconciled",
				mutate:      func(s *MonthlyCloseCompletenessSummary) { s.StrictReconciled = false },
				wantPointer: "/strictReconciled",
			},
			{
				name:        "negative openBlockingCount",
				mutate:      func(s *MonthlyCloseCompletenessSummary) { s.OpenBlockingCount = -1 },
				wantPointer: "/openBlockingCount",
			},
			{
				name:        "negative authorizedCount",
				mutate:      func(s *MonthlyCloseCompletenessSummary) { s.AuthorizedCount = -1 },
				wantPointer: "/authorizedCount",
			},
			{
				name:        "negative pendingSettlements",
				mutate:      func(s *MonthlyCloseCompletenessSummary) { s.PendingSettlements = -1 },
				wantPointer: "/pendingSettlements",
			},
			{
				name:        "nil missingCoverageRefs",
				mutate:      func(s *MonthlyCloseCompletenessSummary) { s.MissingCoverageRefs = nil },
				wantPointer: "/missingCoverageRefs",
			},
			{
				name: "invalid missingCoverageRefs element",
				mutate: func(s *MonthlyCloseCompletenessSummary) {
					s.MissingCoverageRefs = []SourceTargetRef{"not-valid"}
				},
				wantPointer: "/missingCoverageRefs/0",
			},
			{
				name: "invalid period",
				mutate: func(s *MonthlyCloseCompletenessSummary) {
					s.Period = DateRange{From: "2026-06-30", Through: "2026-06-01"}
				},
				wantPointer: "/period/through",
			},
			{
				name:        "invalid asOf",
				mutate:      func(s *MonthlyCloseCompletenessSummary) { s.AsOf = "2026-02-29" },
				wantPointer: "/asOf",
			},
		}
		for _, tc := range badCases {
			t.Run(tc.name, func(t *testing.T) {
				s := sampleMonthlyCloseCompletenessSummary()
				tc.mutate(s)
				err := s.Validate()
				if err == nil {
					t.Fatalf("expected validation error for %s", tc.name)
				}
				if ptr, ok := InputPointer(err); !ok || ptr != tc.wantPointer {
					t.Fatalf("pointer = (%q, %v), want %q (err: %v)", ptr, ok, tc.wantPointer, err)
				}
			})
		}
	})
}
