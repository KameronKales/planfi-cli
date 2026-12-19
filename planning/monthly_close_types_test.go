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
	if got := monthlyCloseCanonicalGateOrder(); got != wantOrder {
		t.Fatalf("gate order = %v, want %v", got, wantOrder)
	}
	for _, code := range wantOrder {
		if !IsValidMonthlyCloseGateCode(code) {
			t.Fatalf("expected gate code %q valid", code)
		}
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
