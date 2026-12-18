package planning

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
)

func sampleHouseholdMandate() HouseholdMandate {
	return HouseholdMandate{
		CashReserveFloor:    USDFromCents(2000000), // $20,000.00
		CashReserveTarget:   USDFromCents(3500000), // $35,000.00
		MonthlyInvestTarget: USDFromCents(250000),  // $2,500.00
		AllocationTargets: []MandateAllocationTarget{
			{AssetClass: "us_equity", TargetBps: 6000, BandBps: 500},
			{AssetClass: "bonds", TargetBps: 3000, BandBps: 300},
			{AssetClass: "intl_equity", TargetBps: 1000, BandBps: 250},
		},
		MaxSingleStockBps:           1000,
		MinUmbrellaCoverageRatioBps: 10000,
		TaxPriorityOrder: []string{
			TaxPriorityEmergencyCash,
			TaxPriority401kMatch,
			TaxPriorityHSA,
			TaxPriority401kMax,
			TaxPriorityTaxableBrokerage,
		},
		AlertMaterialityUSD: USDFromCents(50000), // $500.00
		FamilyPriorities: []string{
			"Fund 529 college savings before taxable investing",
			"Maintain portable umbrella liability coverage",
		},
	}
}

func assertMandateInvalidPointer(t *testing.T, err error, wantPointer string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected ErrInvalidInput at %q, got nil", wantPointer)
	}
	if !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput, got %T: %v", err, err)
	}
	ptr, ok := InputPointer(err)
	if !ok || ptr != wantPointer {
		t.Fatalf("expected pointer %q (ok=true), got %q (ok=%v); err=%v", wantPointer, ptr, ok, err)
	}
}

func TestHouseholdMandateTypes(t *testing.T) {
	t.Parallel()

	t.Run("exported constants and canonical tax priority tokens", func(t *testing.T) {
		if HouseholdMandateSchemaVersion != 1 {
			t.Fatalf("HouseholdMandateSchemaVersion = %d, want 1", HouseholdMandateSchemaVersion)
		}
		if HouseholdMandateDefaultID != "default" {
			t.Fatalf("HouseholdMandateDefaultID = %q, want default", HouseholdMandateDefaultID)
		}
		if HouseholdMandateMaxUSDCents != 100_000_000_000 {
			t.Fatalf("HouseholdMandateMaxUSDCents = %d, want 100000000000", HouseholdMandateMaxUSDCents)
		}
		if HouseholdMandateMaxRatioBps != 100000 {
			t.Fatalf("HouseholdMandateMaxRatioBps = %d, want 100000", HouseholdMandateMaxRatioBps)
		}
		if HouseholdMandateMaxPriorities != 20 {
			t.Fatalf("HouseholdMandateMaxPriorities = %d, want 20", HouseholdMandateMaxPriorities)
		}
		if HouseholdMandateMaxPriorityBytes != 160 {
			t.Fatalf("HouseholdMandateMaxPriorityBytes = %d, want 160", HouseholdMandateMaxPriorityBytes)
		}

		allTokens := []string{
			TaxPriorityEmergencyCash,
			TaxPriorityHighInterestDebt,
			TaxPriority401kMatch,
			TaxPriorityHSA,
			TaxPriorityRothIRA,
			TaxPriority401kMax,
			TaxPriority529,
			TaxPriorityTaxableBrokerage,
		}
		for _, tok := range allTokens {
			if !IsValidTaxPriorityToken(tok) {
				t.Fatalf("expected canonical token %q to be valid", tok)
			}
		}
		for _, bad := range []string{"", "HSA", "401k", "brokerage", " hsa ", "emergency-cash"} {
			if IsValidTaxPriorityToken(bad) {
				t.Fatalf("expected token %q to be invalid", bad)
			}
		}
	})

	t.Run("valid JSON round-trips for payload and request structs", func(t *testing.T) {
		m := sampleHouseholdMandate()
		canon, err := m.Canonical()
		if err != nil {
			t.Fatalf("Canonical failed: %v", err)
		}
		raw, err := json.Marshal(canon)
		if err != nil {
			t.Fatalf("Marshal failed: %v", err)
		}
		var roundTrip HouseholdMandate
		if err := json.Unmarshal(raw, &roundTrip); err != nil {
			t.Fatalf("Unmarshal failed: %v", err)
		}
		if err := roundTrip.Validate(); err != nil {
			t.Fatalf("roundTrip.Validate failed: %v", err)
		}
		if !slices.Equal(roundTrip.AllocationTargets, canon.AllocationTargets) {
			t.Fatalf("allocationTargets mismatch: got %+v, want %+v", roundTrip.AllocationTargets, canon.AllocationTargets)
		}
		if !slices.Equal(roundTrip.TaxPriorityOrder, canon.TaxPriorityOrder) {
			t.Fatalf("taxPriorityOrder mismatch: got %v, want %v", roundTrip.TaxPriorityOrder, canon.TaxPriorityOrder)
		}
		if !slices.Equal(roundTrip.FamilyPriorities, canon.FamilyPriorities) {
			t.Fatalf("familyPriorities mismatch: got %v, want %v", roundTrip.FamilyPriorities, canon.FamilyPriorities)
		}

		// SaveHouseholdMandateRequest (create and replace with provenance).
		saveReq := SaveHouseholdMandateRequest{
			Payload:          m,
			EffectiveAt:      "2026-04-01",
			ExpectedRevision: Revision("1"),
			ActorEntityID:    "person-alex",
			SourceDocID:      "doc-mandate-2026",
			ProposalID:       "prop-mandate-1",
		}
		saveRaw, err := json.Marshal(saveReq)
		if err != nil {
			t.Fatalf("marshal SaveHouseholdMandateRequest: %v", err)
		}
		var decodedSave SaveHouseholdMandateRequest
		if err := json.Unmarshal(saveRaw, &decodedSave); err != nil {
			t.Fatalf("unmarshal SaveHouseholdMandateRequest: %v", err)
		}
		if err := decodedSave.Validate(); err != nil {
			t.Fatalf("decodedSave.Validate: %v", err)
		}

		// GetHouseholdMandateRequest (empty and with asOf).
		var getEmpty GetHouseholdMandateRequest
		if err := json.Unmarshal([]byte(`{}`), &getEmpty); err != nil {
			t.Fatalf("unmarshal empty GetHouseholdMandateRequest: %v", err)
		}
		if err := getEmpty.Validate(); err != nil {
			t.Fatalf("empty GetHouseholdMandateRequest.Validate: %v", err)
		}
		if getEmpty.AsOf != "" {
			t.Fatalf("expected empty AsOf, got %q", getEmpty.AsOf)
		}

		var getAsOf GetHouseholdMandateRequest
		if err := json.Unmarshal([]byte(`{"asOf":"2026-04-01"}`), &getAsOf); err != nil {
			t.Fatalf("unmarshal asOf GetHouseholdMandateRequest: %v", err)
		}
		if err := getAsOf.Validate(); err != nil {
			t.Fatalf("asOf GetHouseholdMandateRequest.Validate: %v", err)
		}
		if getAsOf.AsOf != "2026-04-01" {
			t.Fatalf("expected AsOf 2026-04-01, got %q", getAsOf.AsOf)
		}

		// ArchiveHouseholdMandateRequest.
		archiveReq := ArchiveHouseholdMandateRequest{
			EffectiveAt:      "2026-06-01",
			ExpectedRevision: Revision("2"),
			ActorEntityID:    "person-alex",
			SourceDocID:      "doc-archive-1",
			ProposalID:       "prop-archive-1",
		}
		archiveRaw, err := json.Marshal(archiveReq)
		if err != nil {
			t.Fatalf("marshal ArchiveHouseholdMandateRequest: %v", err)
		}
		var decodedArchive ArchiveHouseholdMandateRequest
		if err := json.Unmarshal(archiveRaw, &decodedArchive); err != nil {
			t.Fatalf("unmarshal ArchiveHouseholdMandateRequest: %v", err)
		}
		if err := decodedArchive.Validate(); err != nil {
			t.Fatalf("decodedArchive.Validate: %v", err)
		}

		// MandateHydrationInfo.
		hydration := MandateHydrationInfo{
			Revision:       Revision("3"),
			EffectiveAt:    "2026-04-01",
			HydratedFields: []string{"reserveFloor", "alertMaterialityUsd"},
		}
		hydRaw, err := json.Marshal(hydration)
		if err != nil {
			t.Fatalf("marshal MandateHydrationInfo: %v", err)
		}
		var decodedHyd MandateHydrationInfo
		if err := json.Unmarshal(hydRaw, &decodedHyd); err != nil {
			t.Fatalf("unmarshal MandateHydrationInfo: %v", err)
		}
		canonHyd, err := decodedHyd.Canonical()
		if err != nil {
			t.Fatalf("decodedHyd.Canonical: %v", err)
		}
		if !slices.Equal(canonHyd.HydratedFields, []string{"alertMaterialityUsd", "reserveFloor"}) {
			t.Fatalf("got sorted hydratedFields %v", canonHyd.HydratedFields)
		}
	})

	t.Run("strict contractjson decoding rejects unknown fields, duplicates, missing fields, and nulls", func(t *testing.T) {
		validMandateRaw := `{
			"cashReserveFloor":{"currency":"USD","amount":"20000.00"},
			"cashReserveTarget":{"currency":"USD","amount":"35000.00"},
			"monthlyInvestTarget":{"currency":"USD","amount":"2500.00"},
			"allocationTargets":[{"assetClass":"us_equity","targetBps":6000,"bandBps":500},{"assetClass":"bonds","targetBps":4000,"bandBps":300}],
			"maxSingleStockBps":1000,
			"minUmbrellaCoverageRatioBps":10000,
			"taxPriorityOrder":["emergency_cash","401k_match"],
			"alertMaterialityUsd":{"currency":"USD","amount":"500.00"},
			"familyPriorities":["Keep emergency fund liquid"]
		}`

		mandateCases := []struct {
			name        string
			raw         string
			wantPointer string
		}{
			{
				name:        "unknown top-level field",
				raw:         strings.Replace(validMandateRaw, `"maxSingleStockBps":1000,`, `"maxSingleStockBps":1000,"extraField":true,`, 1),
				wantPointer: "/extraField",
			},
			{
				name:        "duplicate key",
				raw:         strings.Replace(validMandateRaw, `"maxSingleStockBps":1000,`, `"maxSingleStockBps":1000,"maxSingleStockBps":1000,`, 1),
				wantPointer: "/maxSingleStockBps",
			},
			{
				name:        "missing required field",
				raw:         strings.Replace(validMandateRaw, `"maxSingleStockBps":1000,`, ``, 1),
				wantPointer: "/maxSingleStockBps",
			},
			{
				name:        "null familyPriorities",
				raw:         strings.Replace(validMandateRaw, `["Keep emergency fund liquid"]`, `null`, 1),
				wantPointer: "/familyPriorities",
			},
			{
				name:        "null element inside familyPriorities",
				raw:         strings.Replace(validMandateRaw, `["Keep emergency fund liquid"]`, `["Keep emergency fund liquid", null]`, 1),
				wantPointer: "/familyPriorities/1",
			},
			{
				name:        "null element inside taxPriorityOrder",
				raw:         strings.Replace(validMandateRaw, `["emergency_cash","401k_match"]`, `["emergency_cash", null]`, 1),
				wantPointer: "/taxPriorityOrder/1",
			},
			{
				name:        "null element inside allocationTargets",
				raw:         strings.Replace(validMandateRaw, `{"assetClass":"bonds","targetBps":4000,"bandBps":300}`, `null`, 1),
				wantPointer: "/allocationTargets/1",
			},
			{
				name:        "unknown field inside allocationTargets element",
				raw:         strings.Replace(validMandateRaw, `"bandBps":300`, `"bandBps":300,"unknown":1`, 1),
				wantPointer: "/allocationTargets/1/unknown",
			},
			{
				name:        "non-integer targetBps",
				raw:         strings.Replace(validMandateRaw, `"targetBps":6000`, `"targetBps":6000.5`, 1),
				wantPointer: "/allocationTargets/0/targetBps",
			},
			{
				name:        "invalid USD fractional precision",
				raw:         strings.Replace(validMandateRaw, `"amount":"20000.00"`, `"amount":"20000.001"`, 1),
				wantPointer: "/cashReserveFloor/amount",
			},
		}
		for _, tc := range mandateCases {
			t.Run(tc.name, func(t *testing.T) {
				var m HouseholdMandate
				assertMandateInvalidPointer(t, json.Unmarshal([]byte(tc.raw), &m), tc.wantPointer)
			})
		}

		// SaveHouseholdMandateRequest strict decoding.
		var saveReq SaveHouseholdMandateRequest
		assertMandateInvalidPointer(t, json.Unmarshal([]byte(`{"payload":`+validMandateRaw+`,"effectiveAt":"2026-04-01","id":"default"}`), &saveReq), "/id")
		assertMandateInvalidPointer(t, json.Unmarshal([]byte(`{"payload":`+validMandateRaw+`,"effectiveAt":"2026-04-01","expectedRevision":""}`), &saveReq), "/expectedRevision")
		assertMandateInvalidPointer(t, json.Unmarshal([]byte(`{"payload":`+validMandateRaw+`,"effectiveAt":"2026-04-01","expectedRevision":null}`), &saveReq), "/expectedRevision")
		assertMandateInvalidPointer(t, json.Unmarshal([]byte(`{"payload":`+validMandateRaw+`,"effectiveAt":"2026-04-01","actorEntityId":"  "}`), &saveReq), "/actorEntityId")
		assertMandateInvalidPointer(t, json.Unmarshal([]byte(`{"payload":`+validMandateRaw+`,"effectiveAt":"2026-04-01","sourceDocId":""}`), &saveReq), "/sourceDocId")
		assertMandateInvalidPointer(t, json.Unmarshal([]byte(`{"payload":`+validMandateRaw+`,"effectiveAt":"2026-04-01","proposalId":null}`), &saveReq), "/proposalId")
		assertMandateInvalidPointer(t, json.Unmarshal([]byte(`{"payload":`+strings.Replace(validMandateRaw, `"bandBps":500`, `"bandBps":500,"bad":1`, 1)+`,"effectiveAt":"2026-04-01"}`), &saveReq), "/payload/allocationTargets/0/bad")

		// GetHouseholdMandateRequest strict decoding.
		var getReq GetHouseholdMandateRequest
		assertMandateInvalidPointer(t, json.Unmarshal([]byte(`{"id":"default"}`), &getReq), "/id")
		assertMandateInvalidPointer(t, json.Unmarshal([]byte(`{"asOf":null}`), &getReq), "/asOf")
		assertMandateInvalidPointer(t, json.Unmarshal([]byte(`{"asOf":""}`), &getReq), "/asOf")
		assertMandateInvalidPointer(t, json.Unmarshal([]byte(`{"asOf":"   "}`), &getReq), "/asOf")

		// ArchiveHouseholdMandateRequest strict decoding.
		var archReq ArchiveHouseholdMandateRequest
		assertMandateInvalidPointer(t, json.Unmarshal([]byte(`{"id":"default","effectiveAt":"2026-04-01","expectedRevision":"1"}`), &archReq), "/id")
		assertMandateInvalidPointer(t, json.Unmarshal([]byte(`{"effectiveAt":"2026-04-01"}`), &archReq), "/expectedRevision")
		assertMandateInvalidPointer(t, json.Unmarshal([]byte(`{"expectedRevision":"1"}`), &archReq), "/effectiveAt")
		assertMandateInvalidPointer(t, json.Unmarshal([]byte(`{"effectiveAt":"2026-04-01","expectedRevision":"1","actorEntityId":""}`), &archReq), "/actorEntityId")
		assertMandateInvalidPointer(t, json.Unmarshal([]byte(`{"effectiveAt":"2026-04-01","expectedRevision":"1","sourceDocId":null}`), &archReq), "/sourceDocId")

		// MandateHydrationInfo strict decoding.
		var hyd MandateHydrationInfo
		assertMandateInvalidPointer(t, json.Unmarshal([]byte(`{"revision":"1","effectiveAt":"2026-04-01","hydratedFields":["reserveFloor"],"extra":1}`), &hyd), "/extra")
		assertMandateInvalidPointer(t, json.Unmarshal([]byte(`{"revision":"1","effectiveAt":"2026-04-01","hydratedFields":null}`), &hyd), "/hydratedFields")
		assertMandateInvalidPointer(t, json.Unmarshal([]byte(`{"revision":"1","effectiveAt":"2026-04-01","hydratedFields":["reserveFloor",null]}`), &hyd), "/hydratedFields/1")
	})
}

func TestHouseholdMandateCanonical(t *testing.T) {
	t.Parallel()

	t.Run("sorts AllocationTargets ascending while preserving TaxPriorityOrder and FamilyPriorities caller order", func(t *testing.T) {
		m1 := sampleHouseholdMandate()
		m1.AllocationTargets = []MandateAllocationTarget{
			{AssetClass: "us_equity", TargetBps: 5000, BandBps: 500},
			{AssetClass: "cash", TargetBps: 1000, BandBps: 200},
			{AssetClass: "bonds", TargetBps: 3000, BandBps: 300},
			{AssetClass: "intl_equity", TargetBps: 1000, BandBps: 250},
		}
		m1.TaxPriorityOrder = []string{
			TaxPriorityTaxableBrokerage,
			TaxPriorityHSA,
			TaxPriority401kMatch,
			TaxPriorityEmergencyCash,
		}
		m1.FamilyPriorities = []string{
			"  Zebra priority second alphabetically but first by rank  ",
			"  Alpha priority first alphabetically but second by rank  ",
		}

		// Same logical mandate with differently ordered AllocationTargets.
		m2 := m1
		m2.AllocationTargets = []MandateAllocationTarget{
			{AssetClass: "bonds", TargetBps: 3000, BandBps: 300},
			{AssetClass: "intl_equity", TargetBps: 1000, BandBps: 250},
			{AssetClass: "us_equity", TargetBps: 5000, BandBps: 500},
			{AssetClass: "cash", TargetBps: 1000, BandBps: 200},
		}

		c1, err := m1.Canonical()
		if err != nil {
			t.Fatalf("m1.Canonical failed: %v", err)
		}
		c2, err := m2.Canonical()
		if err != nil {
			t.Fatalf("m2.Canonical failed: %v", err)
		}

		wantClasses := []string{"bonds", "cash", "intl_equity", "us_equity"}
		for i, want := range wantClasses {
			if c1.AllocationTargets[i].AssetClass != want {
				t.Fatalf("AllocationTargets[%d] = %q, want %q", i, c1.AllocationTargets[i].AssetClass, want)
			}
		}
		if !slices.Equal(c1.TaxPriorityOrder, []string{
			TaxPriorityTaxableBrokerage,
			TaxPriorityHSA,
			TaxPriority401kMatch,
			TaxPriorityEmergencyCash,
		}) {
			t.Fatalf("TaxPriorityOrder caller order was not preserved: %v", c1.TaxPriorityOrder)
		}
		if !slices.Equal(c1.FamilyPriorities, []string{
			"Zebra priority second alphabetically but first by rank",
			"Alpha priority first alphabetically but second by rank",
		}) {
			t.Fatalf("FamilyPriorities trimming/order mismatch: %v", c1.FamilyPriorities)
		}

		b1, err := json.Marshal(c1)
		if err != nil {
			t.Fatalf("marshal c1: %v", err)
		}
		b2, err := json.Marshal(c2)
		if err != nil {
			t.Fatalf("marshal c2: %v", err)
		}
		if string(b1) != string(b2) {
			t.Fatalf("canonical JSON must be byte-identical across target orderings:\nc1=%s\nc2=%s", b1, b2)
		}

		// Mutating caller slices must not affect canonical copy.
		m1.AllocationTargets[0].AssetClass = "mutated"
		m1.TaxPriorityOrder[0] = "mutated"
		m1.FamilyPriorities[0] = "mutated"
		if c1.AllocationTargets[0].AssetClass != "bonds" || c1.TaxPriorityOrder[0] != TaxPriorityTaxableBrokerage || c1.FamilyPriorities[0] != "Zebra priority second alphabetically but first by rank" {
			t.Fatalf("Canonical copy aliased caller slices")
		}
	})

	t.Run("nil FamilyPriorities canonicalizes to non-nil empty slice serialized as []", func(t *testing.T) {
		m := sampleHouseholdMandate()
		m.FamilyPriorities = nil

		canon, err := m.Canonical()
		if err != nil {
			t.Fatalf("Canonical failed: %v", err)
		}
		if canon.FamilyPriorities == nil || len(canon.FamilyPriorities) != 0 {
			t.Fatalf("expected non-nil empty FamilyPriorities, got %#v", canon.FamilyPriorities)
		}
		raw, err := json.Marshal(canon)
		if err != nil {
			t.Fatalf("Marshal failed: %v", err)
		}
		if !strings.Contains(string(raw), `"familyPriorities":[]`) {
			t.Fatalf("expected non-null [] in JSON, got %s", raw)
		}
	})

	t.Run("MandateHydrationInfo canonical sorts HydratedFields without aliasing", func(t *testing.T) {
		in := MandateHydrationInfo{
			Revision:       Revision("4"),
			EffectiveAt:    "2026-04-01",
			HydratedFields: []string{"targets", "rebalanceBandPct", "alertMaterialityUsd"},
		}
		canon, err := in.Canonical()
		if err != nil {
			t.Fatalf("Canonical failed: %v", err)
		}
		if !slices.Equal(canon.HydratedFields, []string{"alertMaterialityUsd", "rebalanceBandPct", "targets"}) {
			t.Fatalf("got %v", canon.HydratedFields)
		}
		in.HydratedFields[0] = "mutated"
		if canon.HydratedFields[0] != "alertMaterialityUsd" {
			t.Fatalf("MandateHydrationInfo.Canonical aliased caller slice")
		}
	})
}

func TestHouseholdMandateValidation(t *testing.T) {
	t.Parallel()

	t.Run("inclusive boundary values accepted", func(t *testing.T) {
		zeroMandate := HouseholdMandate{
			CashReserveFloor:    USDFromCents(0),
			CashReserveTarget:   USDFromCents(0),
			MonthlyInvestTarget: USDFromCents(0),
			AllocationTargets: []MandateAllocationTarget{
				{AssetClass: "cash", TargetBps: 10000, BandBps: 0},
			},
			MaxSingleStockBps:           1,
			MinUmbrellaCoverageRatioBps: 0,
			TaxPriorityOrder:            []string{TaxPriorityEmergencyCash},
			AlertMaterialityUSD:         USDFromCents(0),
			FamilyPriorities:            []string{},
		}
		if err := zeroMandate.Validate(); err != nil {
			t.Fatalf("minimum boundary mandate should be valid: %v", err)
		}

		maxPriorities := make([]string, HouseholdMandateMaxPriorities)
		for i := range maxPriorities {
			// Ensure each priority is distinct and up to 160 UTF-8 bytes.
			maxPriorities[i] = strings.Repeat("a", HouseholdMandateMaxPriorityBytes-2) + string(rune('a'+i/26)) + string(rune('a'+i%26))
		}
		maxMandate := HouseholdMandate{
			CashReserveFloor:    USDFromCents(HouseholdMandateMaxUSDCents),
			CashReserveTarget:   USDFromCents(HouseholdMandateMaxUSDCents),
			MonthlyInvestTarget: USDFromCents(HouseholdMandateMaxUSDCents),
			AllocationTargets: []MandateAllocationTarget{
				{AssetClass: "us_equity", TargetBps: 4000, BandBps: 10000},
				{AssetClass: "intl_equity", TargetBps: 2000, BandBps: 500},
				{AssetClass: "bonds", TargetBps: 2000, BandBps: 500},
				{AssetClass: "reit", TargetBps: 1000, BandBps: 250},
				{AssetClass: "cash", TargetBps: 1000, BandBps: 100},
				{AssetClass: "other", TargetBps: 0, BandBps: 0},
			},
			MaxSingleStockBps:           10000,
			MinUmbrellaCoverageRatioBps: HouseholdMandateMaxRatioBps,
			TaxPriorityOrder: []string{
				TaxPriorityEmergencyCash,
				TaxPriorityHighInterestDebt,
				TaxPriority401kMatch,
				TaxPriorityHSA,
				TaxPriorityRothIRA,
				TaxPriority401kMax,
				TaxPriority529,
				TaxPriorityTaxableBrokerage,
			},
			AlertMaterialityUSD: USDFromCents(HouseholdMandateMaxUSDCents),
			FamilyPriorities:    maxPriorities,
		}
		if err := maxMandate.Validate(); err != nil {
			t.Fatalf("maximum boundary mandate should be valid: %v", err)
		}

		// Case-exact distinct FamilyPriorities are allowed.
		caseMandate := sampleHouseholdMandate()
		caseMandate.FamilyPriorities = []string{"College Fund", "college fund"}
		if err := caseMandate.Validate(); err != nil {
			t.Fatalf("case-distinct priorities should be valid: %v", err)
		}
	})

	t.Run("mandate domain violations fail with exact JSON pointers", func(t *testing.T) {
		overMax := USDFromCents(HouseholdMandateMaxUSDCents + 1)
		neg := USDFromCents(-1)

		cases := []struct {
			name        string
			mutate      func(*HouseholdMandate)
			wantPointer string
		}{
			{
				name:        "negative cashReserveFloor",
				mutate:      func(m *HouseholdMandate) { m.CashReserveFloor = neg },
				wantPointer: "/cashReserveFloor",
			},
			{
				name:        "cashReserveFloor above $1B",
				mutate:      func(m *HouseholdMandate) { m.CashReserveFloor = overMax },
				wantPointer: "/cashReserveFloor",
			},
			{
				name:        "negative cashReserveTarget",
				mutate:      func(m *HouseholdMandate) { m.CashReserveTarget = neg },
				wantPointer: "/cashReserveTarget",
			},
			{
				name:        "cashReserveTarget above $1B",
				mutate:      func(m *HouseholdMandate) { m.CashReserveTarget = overMax },
				wantPointer: "/cashReserveTarget",
			},
			{
				name: "cashReserveTarget below cashReserveFloor",
				mutate: func(m *HouseholdMandate) {
					m.CashReserveFloor = USDFromCents(2500000)
					m.CashReserveTarget = USDFromCents(2499999)
				},
				wantPointer: "/cashReserveTarget",
			},
			{
				name:        "negative monthlyInvestTarget",
				mutate:      func(m *HouseholdMandate) { m.MonthlyInvestTarget = neg },
				wantPointer: "/monthlyInvestTarget",
			},
			{
				name:        "monthlyInvestTarget above $1B",
				mutate:      func(m *HouseholdMandate) { m.MonthlyInvestTarget = overMax },
				wantPointer: "/monthlyInvestTarget",
			},
			{
				name:        "empty allocationTargets",
				mutate:      func(m *HouseholdMandate) { m.AllocationTargets = nil },
				wantPointer: "/allocationTargets",
			},
			{
				name: "more than 6 allocationTargets",
				mutate: func(m *HouseholdMandate) {
					m.AllocationTargets = []MandateAllocationTarget{
						{AssetClass: "us_equity", TargetBps: 2000, BandBps: 100},
						{AssetClass: "intl_equity", TargetBps: 2000, BandBps: 100},
						{AssetClass: "bonds", TargetBps: 2000, BandBps: 100},
						{AssetClass: "reit", TargetBps: 1000, BandBps: 100},
						{AssetClass: "cash", TargetBps: 1000, BandBps: 100},
						{AssetClass: "other", TargetBps: 1000, BandBps: 100},
						{AssetClass: "us_equity", TargetBps: 1000, BandBps: 100},
					}
				},
				wantPointer: "/allocationTargets",
			},
			{
				name: "unknown assetClass",
				mutate: func(m *HouseholdMandate) {
					m.AllocationTargets = []MandateAllocationTarget{
						{AssetClass: "crypto", TargetBps: 10000, BandBps: 500},
					}
				},
				wantPointer: "/allocationTargets/0/assetClass",
			},
			{
				name: "duplicate assetClass",
				mutate: func(m *HouseholdMandate) {
					m.AllocationTargets = []MandateAllocationTarget{
						{AssetClass: "us_equity", TargetBps: 6000, BandBps: 500},
						{AssetClass: "us_equity", TargetBps: 4000, BandBps: 500},
					}
				},
				wantPointer: "/allocationTargets/1/assetClass",
			},
			{
				name: "negative targetBps",
				mutate: func(m *HouseholdMandate) {
					m.AllocationTargets = []MandateAllocationTarget{
						{AssetClass: "us_equity", TargetBps: -1, BandBps: 500},
					}
				},
				wantPointer: "/allocationTargets/0/targetBps",
			},
			{
				name: "targetBps over 10000",
				mutate: func(m *HouseholdMandate) {
					m.AllocationTargets = []MandateAllocationTarget{
						{AssetClass: "us_equity", TargetBps: 10001, BandBps: 500},
					}
				},
				wantPointer: "/allocationTargets/0/targetBps",
			},
			{
				name: "negative bandBps",
				mutate: func(m *HouseholdMandate) {
					m.AllocationTargets = []MandateAllocationTarget{
						{AssetClass: "us_equity", TargetBps: 10000, BandBps: -1},
					}
				},
				wantPointer: "/allocationTargets/0/bandBps",
			},
			{
				name: "bandBps over 10000",
				mutate: func(m *HouseholdMandate) {
					m.AllocationTargets = []MandateAllocationTarget{
						{AssetClass: "us_equity", TargetBps: 10000, BandBps: 10001},
					}
				},
				wantPointer: "/allocationTargets/0/bandBps",
			},
			{
				name: "allocationTargets sum 9999 bps",
				mutate: func(m *HouseholdMandate) {
					m.AllocationTargets = []MandateAllocationTarget{
						{AssetClass: "us_equity", TargetBps: 6000, BandBps: 500},
						{AssetClass: "bonds", TargetBps: 3999, BandBps: 300},
					}
				},
				wantPointer: "/allocationTargets",
			},
			{
				name: "allocationTargets sum 10001 bps",
				mutate: func(m *HouseholdMandate) {
					m.AllocationTargets = []MandateAllocationTarget{
						{AssetClass: "us_equity", TargetBps: 6000, BandBps: 500},
						{AssetClass: "bonds", TargetBps: 4001, BandBps: 300},
					}
				},
				wantPointer: "/allocationTargets",
			},
			{
				name:        "maxSingleStockBps zero",
				mutate:      func(m *HouseholdMandate) { m.MaxSingleStockBps = 0 },
				wantPointer: "/maxSingleStockBps",
			},
			{
				name:        "maxSingleStockBps over 10000",
				mutate:      func(m *HouseholdMandate) { m.MaxSingleStockBps = 10001 },
				wantPointer: "/maxSingleStockBps",
			},
			{
				name:        "minUmbrellaCoverageRatioBps negative",
				mutate:      func(m *HouseholdMandate) { m.MinUmbrellaCoverageRatioBps = -1 },
				wantPointer: "/minUmbrellaCoverageRatioBps",
			},
			{
				name:        "minUmbrellaCoverageRatioBps over 100000",
				mutate:      func(m *HouseholdMandate) { m.MinUmbrellaCoverageRatioBps = HouseholdMandateMaxRatioBps + 1 },
				wantPointer: "/minUmbrellaCoverageRatioBps",
			},
			{
				name:        "empty taxPriorityOrder",
				mutate:      func(m *HouseholdMandate) { m.TaxPriorityOrder = nil },
				wantPointer: "/taxPriorityOrder",
			},
			{
				name: "more than 8 taxPriorityOrder tokens",
				mutate: func(m *HouseholdMandate) {
					m.TaxPriorityOrder = []string{
						TaxPriorityEmergencyCash, TaxPriorityHighInterestDebt, TaxPriority401kMatch,
						TaxPriorityHSA, TaxPriorityRothIRA, TaxPriority401kMax,
						TaxPriority529, TaxPriorityTaxableBrokerage, TaxPriorityHSA,
					}
				},
				wantPointer: "/taxPriorityOrder",
			},
			{
				name: "invalid taxPriorityOrder token",
				mutate: func(m *HouseholdMandate) {
					m.TaxPriorityOrder = []string{TaxPriorityEmergencyCash, "crypto_yield"}
				},
				wantPointer: "/taxPriorityOrder/1",
			},
			{
				name: "duplicate taxPriorityOrder token",
				mutate: func(m *HouseholdMandate) {
					m.TaxPriorityOrder = []string{TaxPriorityHSA, TaxPriority401kMatch, TaxPriorityHSA}
				},
				wantPointer: "/taxPriorityOrder/2",
			},
			{
				name:        "negative alertMaterialityUsd",
				mutate:      func(m *HouseholdMandate) { m.AlertMaterialityUSD = neg },
				wantPointer: "/alertMaterialityUsd",
			},
			{
				name:        "alertMaterialityUsd above $1B",
				mutate:      func(m *HouseholdMandate) { m.AlertMaterialityUSD = overMax },
				wantPointer: "/alertMaterialityUsd",
			},
			{
				name: "more than 20 familyPriorities",
				mutate: func(m *HouseholdMandate) {
					items := make([]string, HouseholdMandateMaxPriorities+1)
					for i := range items {
						items[i] = "Priority " + string(rune('A'+i))
					}
					m.FamilyPriorities = items
				},
				wantPointer: "/familyPriorities",
			},
			{
				name:        "blank familyPriorities entry",
				mutate:      func(m *HouseholdMandate) { m.FamilyPriorities = []string{"   "} },
				wantPointer: "/familyPriorities/0",
			},
			{
				name:        "invalid UTF-8 familyPriorities entry",
				mutate:      func(m *HouseholdMandate) { m.FamilyPriorities = []string{string([]byte{0xff, 0xfe})} },
				wantPointer: "/familyPriorities/0",
			},
			{
				name:        "ASCII control char newline in familyPriorities",
				mutate:      func(m *HouseholdMandate) { m.FamilyPriorities = []string{"Line one\nLine two"} },
				wantPointer: "/familyPriorities/0",
			},
			{
				name:        "ASCII control char tab in familyPriorities",
				mutate:      func(m *HouseholdMandate) { m.FamilyPriorities = []string{"Goal\t1"} },
				wantPointer: "/familyPriorities/0",
			},
			{
				name:        "ASCII control char DEL in familyPriorities",
				mutate:      func(m *HouseholdMandate) { m.FamilyPriorities = []string{"Goal\x7f"} },
				wantPointer: "/familyPriorities/0",
			},
			{
				name: "familyPriorities entry over 160 UTF-8 bytes",
				mutate: func(m *HouseholdMandate) {
					m.FamilyPriorities = []string{strings.Repeat("x", HouseholdMandateMaxPriorityBytes+1)}
				},
				wantPointer: "/familyPriorities/0",
			},
			{
				name:        "duplicate familyPriorities after trimming",
				mutate:      func(m *HouseholdMandate) { m.FamilyPriorities = []string{"Fund 529", "  Fund 529  "} },
				wantPointer: "/familyPriorities/1",
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				m := sampleHouseholdMandate()
				tc.mutate(&m)
				assertMandateInvalidPointer(t, m.Validate(), tc.wantPointer)
			})
		}
	})

	t.Run("request and hydration validation errors report exact pointers", func(t *testing.T) {
		validPayload := sampleHouseholdMandate()

		// SaveHouseholdMandateRequest errors.
		badPayload := sampleHouseholdMandate()
		badPayload.MaxSingleStockBps = 0
		assertMandateInvalidPointer(t, (SaveHouseholdMandateRequest{
			Payload:     badPayload,
			EffectiveAt: "2026-04-01",
		}).Validate(), "/payload/maxSingleStockBps")

		for _, badDate := range []string{"", "2026-02-29", "2026-13-01", "2026/04/01", "2026-4-1"} {
			assertMandateInvalidPointer(t, (SaveHouseholdMandateRequest{
				Payload:     validPayload,
				EffectiveAt: badDate,
			}).Validate(), "/effectiveAt")
		}
		assertMandateInvalidPointer(t, (SaveHouseholdMandateRequest{
			Payload:          validPayload,
			EffectiveAt:      "2026-04-01",
			ExpectedRevision: Revision("0"),
		}).Validate(), "/expectedRevision")
		assertMandateInvalidPointer(t, (SaveHouseholdMandateRequest{
			Payload:       validPayload,
			EffectiveAt:   "2026-04-01",
			ActorEntityID: " person-alex ",
		}).Validate(), "/actorEntityId")
		assertMandateInvalidPointer(t, (SaveHouseholdMandateRequest{
			Payload:     validPayload,
			EffectiveAt: "2026-04-01",
			SourceDocID: "doc\n1",
		}).Validate(), "/sourceDocId")
		assertMandateInvalidPointer(t, (SaveHouseholdMandateRequest{
			Payload:     validPayload,
			EffectiveAt: "2026-04-01",
			ProposalID:  strings.Repeat("p", 129),
		}).Validate(), "/proposalId")

		// GetHouseholdMandateRequest errors.
		for _, badDate := range []string{"2026-02-29", "2026-04-31", "not-a-date"} {
			assertMandateInvalidPointer(t, (GetHouseholdMandateRequest{AsOf: badDate}).Validate(), "/asOf")
		}

		// ArchiveHouseholdMandateRequest errors.
		assertMandateInvalidPointer(t, (ArchiveHouseholdMandateRequest{
			EffectiveAt:      "2026-02-29",
			ExpectedRevision: Revision("1"),
		}).Validate(), "/effectiveAt")
		assertMandateInvalidPointer(t, (ArchiveHouseholdMandateRequest{
			EffectiveAt:      "2026-04-01",
			ExpectedRevision: Revision(""),
		}).Validate(), "/expectedRevision")
		assertMandateInvalidPointer(t, (ArchiveHouseholdMandateRequest{
			EffectiveAt:      "2026-04-01",
			ExpectedRevision: Revision("1"),
			ActorEntityID:    "bad\tid",
		}).Validate(), "/actorEntityId")

		// MandateHydrationInfo errors.
		assertMandateInvalidPointer(t, (MandateHydrationInfo{
			Revision:       Revision("0"),
			EffectiveAt:    "2026-04-01",
			HydratedFields: []string{"reserveFloor"},
		}).Validate(), "/revision")
		assertMandateInvalidPointer(t, (MandateHydrationInfo{
			Revision:       Revision("1"),
			EffectiveAt:    "2026-02-29",
			HydratedFields: []string{"reserveFloor"},
		}).Validate(), "/effectiveAt")
		assertMandateInvalidPointer(t, (MandateHydrationInfo{
			Revision:       Revision("1"),
			EffectiveAt:    "2026-04-01",
			HydratedFields: nil,
		}).Validate(), "/hydratedFields")
		assertMandateInvalidPointer(t, (MandateHydrationInfo{
			Revision:       Revision("1"),
			EffectiveAt:    "2026-04-01",
			HydratedFields: []string{"reserveFloor", " reserveFloor "},
		}).Validate(), "/hydratedFields/1")
		assertMandateInvalidPointer(t, (MandateHydrationInfo{
			Revision:       Revision("1"),
			EffectiveAt:    "2026-04-01",
			HydratedFields: []string{"reserveFloor", "reserveFloor"},
		}).Validate(), "/hydratedFields/1")
	})
}

func TestHouseholdMandateSecretRejection(t *testing.T) {
	t.Parallel()

	bip39Twelve := "abandon ability able about above absent absorb abstract absurd abuse access accident"
	bip39TwentyFour := "abandon ability able about above absent absorb abstract absurd abuse access accident acoustic acquire across act action actor actress actual adapt add addict address"
	hex256 := "0x0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	hdKey := "xprv9s21ZrQH143K3QTDL4LXw2F7HEK3wJUD2nW2nRk4stbPy6cq3jPPqjiChkVvvNKmPGJxWUtg6LnF5kejMRNNU3TGtRBeJgk33yuGBxrMPHi"
	wifKey := "5HueCGU8rMjxEXxiPuD5BDku4MkFqeZyd4dZ1jvhTVqvbTLvyTJ"

	cases := []struct {
		name      string
		input     string
		noEchoTok string
	}{
		{
			name:      "PEM private key block",
			input:     "-----BEGIN " + "PRIVATE KEY-----\nMIIEvQIBADANBgkqhkiG9w0\n-----END " + "PRIVATE KEY-----",
			noEchoTok: "MIIEvQIBADANBgkqhkiG9w0",
		},
		{
			name:      "PEM RSA private key block",
			input:     "-----BEGIN RSA " + "PRIVATE KEY-----\nSYNTHETICRSABODY999\n-----END RSA " + "PRIVATE KEY-----",
			noEchoTok: "SYNTHETICRSABODY999",
		},
		{
			name:      "HD extended private key",
			input:     "Backup " + hdKey,
			noEchoTok: "xprv9s21ZrQH143K3QTDL4LXw2F7HEK3wJUD2nW2nRk4",
		},
		{
			name:      "WIF private key",
			input:     "Cold wallet " + wifKey,
			noEchoTok: wifKey,
		},
		{
			name:      "256-bit hex private key",
			input:     "Key " + hex256,
			noEchoTok: "0123456789abcdef0123456789abcdef",
		},
		{
			name:      "12-word BIP-39 mnemonic",
			input:     bip39Twelve,
			noEchoTok: "abandon",
		},
		{
			name:      "24-word BIP-39 mnemonic exceeding 160 bytes",
			input:     bip39TwentyFour,
			noEchoTok: "acoustic",
		},
		{
			name:      "explicit seed phrase label",
			input:     "seed phrase: vault backup alpha",
			noEchoTok: "vault backup alpha",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := sampleHouseholdMandate()
			m.FamilyPriorities = []string{"Keep 6 months of expenses liquid", tc.input}

			err := m.Validate()
			assertMandateInvalidPointer(t, err, "/familyPriorities/1")
			if strings.Contains(err.Error(), tc.noEchoTok) {
				t.Fatalf("error message echoed rejected secret token %q: %v", tc.noEchoTok, err)
			}

			// Verify nested SaveHouseholdMandateRequest reports /payload/familyPriorities/1 without echoing.
			req := SaveHouseholdMandateRequest{
				Payload:     m,
				EffectiveAt: "2026-04-01",
			}
			reqErr := req.Validate()
			assertMandateInvalidPointer(t, reqErr, "/payload/familyPriorities/1")
			if strings.Contains(reqErr.Error(), tc.noEchoTok) {
				t.Fatalf("request error echoed rejected secret token %q: %v", tc.noEchoTok, reqErr)
			}
		})
	}

	t.Run("ordinary non-secret family priorities pass offline scan", func(t *testing.T) {
		m := sampleHouseholdMandate()
		m.FamilyPriorities = []string{
			"Keep 6 months of core expenses in FDIC-insured savings",
			"Max employer 401(k) match and HSA before funding taxable brokerage",
			"Pay off primary mortgage before age 55",
			"Review umbrella policy annually with advisor",
		}
		if err := m.Validate(); err != nil {
			t.Fatalf("legitimate priorities should pass secret scan: %v", err)
		}
	})
}
