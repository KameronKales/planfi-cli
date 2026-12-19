package planning

import (
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
)

func TestHouseholdDeadlinesTypesCategoriesAndDefaults(t *testing.T) {
	wantCategories := []string{
		DeadlineCategoryBudgetBill,
		DeadlineCategoryEstimatedTax,
		DeadlineCategoryRMD,
		DeadlineCategoryEquityVesting,
		DeadlineCategoryOpenEnrollment,
		DeadlineCategoryInsuranceRenewal,
		DeadlineCategoryPropertyTax,
		DeadlineCategoryLLCFiling,
		DeadlineCategoryDocumentExpiration,
		DeadlineCategoryEstateReview,
	}
	gotCategories := CanonicalDeadlineCategories()
	if !slices.Equal(gotCategories, wantCategories) {
		t.Fatalf("CanonicalDeadlineCategories() = %v, want %v", gotCategories, wantCategories)
	}
	if len(gotCategories) != 10 {
		t.Fatalf("expected 10 canonical categories, got %d", len(gotCategories))
	}
	for _, cat := range wantCategories {
		if !IsValidDeadlineCategory(cat) {
			t.Fatalf("IsValidDeadlineCategory(%q) = false, want true", cat)
		}
	}
	if IsValidDeadlineCategory("unknown_category") || IsValidDeadlineCategory("") {
		t.Fatal("IsValidDeadlineCategory accepted invalid category")
	}

	// Mutating returned slice must not affect canonical list.
	gotCategories[0] = "mutated"
	if CanonicalDeadlineCategories()[0] != DeadlineCategoryBudgetBill {
		t.Fatal("CanonicalDeadlineCategories did not return a defensive copy")
	}

	for _, status := range []string{DeadlineStatusOverdue, DeadlineStatusDueToday, DeadlineStatusUpcoming} {
		if !IsValidDeadlineStatus(status) {
			t.Fatalf("IsValidDeadlineStatus(%q) = false, want true", status)
		}
	}
	if IsValidDeadlineStatus("past_due") {
		t.Fatal("IsValidDeadlineStatus accepted invalid status")
	}
	for _, sev := range []string{DeadlineSeverityCritical, DeadlineSeverityWarning, DeadlineSeverityInfo} {
		if !IsValidDeadlineSeverity(sev) {
			t.Fatalf("IsValidDeadlineSeverity(%q) = false, want true", sev)
		}
	}
	if IsValidDeadlineSeverity("urgent") {
		t.Fatal("IsValidDeadlineSeverity accepted invalid severity")
	}

	// Minimal valid request applies canonical defaults.
	var req HouseholdDeadlinesRequest
	if err := json.Unmarshal([]byte(`{"from":"2026-01-01","through":"2026-12-31"}`), &req); err != nil {
		t.Fatalf("unmarshal minimal request: %v", err)
	}
	if req.EffectiveAsOf() != "2026-01-01" {
		t.Fatalf("EffectiveAsOf() = %q, want 2026-01-01", req.EffectiveAsOf())
	}
	if !req.EffectiveIncludeStatutoryDefaults() {
		t.Fatal("EffectiveIncludeStatutoryDefaults() = false, want true")
	}
	if req.EffectiveEstateReviewIntervalYears() != 3 {
		t.Fatalf("EffectiveEstateReviewIntervalYears() = %d, want 3", req.EffectiveEstateReviewIntervalYears())
	}
	for _, cat := range wantCategories {
		if !req.IncludesCategory(cat) {
			t.Fatalf("IncludesCategory(%q) = false on unfiltered request", cat)
		}
	}

	// Same-day window (0-day span) and exact 1827-day window (2024-01-01..2029-01-01, 2 leap days) succeed.
	var sameDay HouseholdDeadlinesRequest
	if err := json.Unmarshal([]byte(`{"from":"2026-06-15","through":"2026-06-15"}`), &sameDay); err != nil {
		t.Fatalf("same-day window should succeed: %v", err)
	}
	var maxSpan HouseholdDeadlinesRequest
	if err := json.Unmarshal([]byte(`{
		"from": "2024-01-01",
		"through": "2029-01-01",
		"asOf": "2026-06-15",
		"categories": ["estimated_tax", "rmd"],
		"scenario": "base",
		"owners": [{"id": "pat", "birthDate": "1953-06-10"}],
		"includeStatutoryDefaults": false,
		"estateReviewIntervalYears": 10
	}`), &maxSpan); err != nil {
		t.Fatalf("exact 1827-day window should succeed: %v", err)
	}
	if maxSpan.EffectiveAsOf() != "2026-06-15" {
		t.Fatalf("EffectiveAsOf() = %q, want 2026-06-15", maxSpan.EffectiveAsOf())
	}
	if maxSpan.EffectiveIncludeStatutoryDefaults() {
		t.Fatal("EffectiveIncludeStatutoryDefaults() = true, want false")
	}
	if maxSpan.EffectiveEstateReviewIntervalYears() != 10 {
		t.Fatalf("EffectiveEstateReviewIntervalYears() = %d, want 10", maxSpan.EffectiveEstateReviewIntervalYears())
	}
	if !maxSpan.IncludesCategory(DeadlineCategoryRMD) || maxSpan.IncludesCategory(DeadlineCategoryBudgetBill) {
		t.Fatal("IncludesCategory did not honor explicit category filter")
	}

	// Lower bound estateReviewIntervalYears = 1 and explicit empty categories = all.
	var minInterval HouseholdDeadlinesRequest
	if err := json.Unmarshal([]byte(`{"from":"2026-01-01","through":"2026-01-31","categories":[],"estateReviewIntervalYears":1}`), &minInterval); err != nil {
		t.Fatalf("estateReviewIntervalYears=1 with empty categories should succeed: %v", err)
	}
	if minInterval.EffectiveEstateReviewIntervalYears() != 1 {
		t.Fatalf("EffectiveEstateReviewIntervalYears() = %d, want 1", minInterval.EffectiveEstateReviewIntervalYears())
	}
	if !minInterval.IncludesCategory(DeadlineCategoryEstateReview) {
		t.Fatal("empty categories slice should select all categories")
	}
}

func TestHouseholdDeadlinesTypesStrictUnmarshalAndPointers(t *testing.T) {
	invalidRequests := []struct {
		name        string
		raw         string
		wantPointer string
	}{
		{
			name:        "missing from",
			raw:         `{"through":"2026-12-31"}`,
			wantPointer: "/from",
		},
		{
			name:        "missing through",
			raw:         `{"from":"2026-01-01"}`,
			wantPointer: "/through",
		},
		{
			name:        "unknown top-level field",
			raw:         `{"from":"2026-01-01","through":"2026-12-31","extraField":true}`,
			wantPointer: "/extraField",
		},
		{
			name:        "duplicate key",
			raw:         `{"from":"2026-01-01","from":"2026-01-02","through":"2026-12-31"}`,
			wantPointer: "/from",
		},
		{
			name:        "from after through",
			raw:         `{"from":"2026-06-15","through":"2026-06-14"}`,
			wantPointer: "/through",
		},
		{
			name:        "window 1828 days exceeds 1827 cap",
			raw:         `{"from":"2024-01-01","through":"2029-01-02"}`,
			wantPointer: "/through",
		},
		{
			name:        "multi-century window does not overflow duration",
			raw:         `{"from":"1900-01-01","through":"2199-12-31"}`,
			wantPointer: "/through",
		},
		{
			name:        "invalid leap date",
			raw:         `{"from":"2026-02-29","through":"2026-03-01"}`,
			wantPointer: "/from",
		},
		{
			name:        "year below 1900",
			raw:         `{"from":"1899-12-31","through":"1900-01-01"}`,
			wantPointer: "/from",
		},
		{
			name:        "year above 2199",
			raw:         `{"from":"2199-12-31","through":"2200-01-01"}`,
			wantPointer: "/through",
		},
		{
			name:        "explicit blank asOf",
			raw:         `{"from":"2026-01-01","through":"2026-12-31","asOf":""}`,
			wantPointer: "/asOf",
		},
		{
			name:        "null asOf",
			raw:         `{"from":"2026-01-01","through":"2026-12-31","asOf":null}`,
			wantPointer: "/asOf",
		},
		{
			name:        "invalid asOf date",
			raw:         `{"from":"2026-01-01","through":"2026-12-31","asOf":"2026-13-01"}`,
			wantPointer: "/asOf",
		},
		{
			name:        "unknown category enum",
			raw:         `{"from":"2026-01-01","through":"2026-12-31","categories":["rmd","bogus_cat"]}`,
			wantPointer: "/categories/1",
		},
		{
			name:        "duplicate category enum",
			raw:         `{"from":"2026-01-01","through":"2026-12-31","categories":["rmd","rmd"]}`,
			wantPointer: "/categories/1",
		},
		{
			name:        "null element in categories",
			raw:         `{"from":"2026-01-01","through":"2026-12-31","categories":[null]}`,
			wantPointer: "/categories/0",
		},
		{
			name:        "estateReviewIntervalYears zero",
			raw:         `{"from":"2026-01-01","through":"2026-12-31","estateReviewIntervalYears":0}`,
			wantPointer: "/estateReviewIntervalYears",
		},
		{
			name:        "estateReviewIntervalYears above 10",
			raw:         `{"from":"2026-01-01","through":"2026-12-31","estateReviewIntervalYears":11}`,
			wantPointer: "/estateReviewIntervalYears",
		},
		{
			name:        "null includeStatutoryDefaults",
			raw:         `{"from":"2026-01-01","through":"2026-12-31","includeStatutoryDefaults":null}`,
			wantPointer: "/includeStatutoryDefaults",
		},
		{
			name:        "blank scenario",
			raw:         `{"from":"2026-01-01","through":"2026-12-31","scenario":"   "}`,
			wantPointer: "/scenario",
		},
		{
			name:        "invalid owner id whitespace",
			raw:         `{"from":"2026-01-01","through":"2026-12-31","owners":[{"id":" pat ","birthDate":"1953-06-10"}]}`,
			wantPointer: "/owners/0/id",
		},
		{
			name:        "duplicate owner id",
			raw:         `{"from":"2026-01-01","through":"2026-12-31","owners":[{"id":"pat","birthDate":"1953-06-10"},{"id":"pat","birthDate":"1954-06-10"}]}`,
			wantPointer: "/owners/1/id",
		},
		{
			name:        "invalid owner birthDate",
			raw:         `{"from":"2026-01-01","through":"2026-12-31","owners":[{"id":"pat","birthDate":"1953-02-30"}]}`,
			wantPointer: "/owners/0/birthDate",
		},
		{
			name:        "unknown field inside owner",
			raw:         `{"from":"2026-01-01","through":"2026-12-31","owners":[{"id":"pat","birthDate":"1953-06-10","extra":1}]}`,
			wantPointer: "/owners/0/extra",
		},
		{
			name:        "null element in owners",
			raw:         `{"from":"2026-01-01","through":"2026-12-31","owners":[null]}`,
			wantPointer: "/owners/0",
		},
	}

	for _, tc := range invalidRequests {
		t.Run(tc.name, func(t *testing.T) {
			var req HouseholdDeadlinesRequest
			err := json.Unmarshal([]byte(tc.raw), &req)
			if err == nil {
				t.Fatalf("expected error for %s, got nil", tc.name)
			}
			if !errors.Is(err, contractjson.ErrInvalidInput) {
				t.Fatalf("error %v is not contractjson.ErrInvalidInput", err)
			}
			ptr, ok := contractjson.Pointer(err)
			if !ok || ptr != tc.wantPointer {
				t.Fatalf("pointer = %q (ok=%v), want %q (err=%v)", ptr, ok, tc.wantPointer, err)
			}
		})
	}
}

func TestHouseholdDeadlinesTypesResultRoundTripAndInvariants(t *testing.T) {
	items := []HouseholdDeadlineItem{
		{
			ID:        "rmd:ira-1:2026:first_year_rbd",
			Category:  DeadlineCategoryRMD,
			Subtype:   DeadlineSubtypeFirstYearRBD,
			DueDate:   "2027-04-01",
			Status:    DeadlineStatusUpcoming,
			Severity:  DeadlineSeverityCritical,
			Title:     "2026 First-Year RMD (Required Beginning Date)",
			Amount:    KnownBalance(USDFromCents(1000000)),
			Source:    "investment",
			SourceID:  "ira-1",
			Owner:     "alex",
			Authority: authorityRMD,
			TaxYear:   2026,
		},
		{
			ID:        "estimated-tax:2026-q2",
			Category:  DeadlineCategoryEstimatedTax,
			Subtype:   DeadlineSubtypeEstimatedTaxQ2,
			DueDate:   "2026-06-15",
			Status:    DeadlineStatusDueToday,
			Severity:  DeadlineSeverityWarning,
			Title:     "2026 Q2 Federal Estimated Tax",
			Amount:    Balance{},
			Source:    "statutory",
			Authority: authorityEstimatedTax,
			TaxYear:   2026,
		},
	}
	res := buildHouseholdDeadlinesResult(
		"2026-01-01",
		"2027-12-31",
		"2026-06-15",
		items,
		[]string{"rmd_owner_birth_date:pat", "llc_filing_schedule:entity:rental-llc", "rmd_owner_birth_date:pat"},
	)
	if res.Complete {
		t.Fatal("Complete = true with non-empty missingInputs, want false")
	}
	if !slices.Equal(res.MissingInputs, []string{"llc_filing_schedule:entity:rental-llc", "rmd_owner_birth_date:pat"}) {
		t.Fatalf("MissingInputs = %v", res.MissingInputs)
	}
	if res.Count != 2 || res.OverdueCount != 0 || res.CriticalCount != 1 {
		t.Fatalf("counts = (total=%d, overdue=%d, critical=%d), want (2, 0, 1)", res.Count, res.OverdueCount, res.CriticalCount)
	}

	raw, err := json.Marshal(res)
	if err != nil {
		t.Fatalf("marshal result: %v", err)
	}
	var decoded HouseholdDeadlinesResult
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("round-trip unmarshal result: %v", err)
	}
	if decoded.Count != res.Count || decoded.Complete != res.Complete || len(decoded.Deadlines) != 2 {
		t.Fatalf("round-trip mismatch: got %+v", decoded)
	}

	// Verify strict invariant rejection on tampered result JSON.
	badComplete := `{
		"from":"2026-01-01","through":"2026-12-31","asOf":"2026-01-01",
		"complete":true,"count":0,"overdueCount":0,"criticalCount":0,
		"countsByCategory":[],"deadlines":[],"missingInputs":["rmd_owner_birth_date:pat"]
	}`
	var bad HouseholdDeadlinesResult
	if err := json.Unmarshal([]byte(badComplete), &bad); err == nil {
		t.Fatal("expected error for complete=true with missingInputs")
	} else if ptr, _ := contractjson.Pointer(err); ptr != "/complete" {
		t.Fatalf("pointer = %q, want /complete", ptr)
	}
}

func TestHouseholdDeadlinesStatutoryEstimatedTaxAndDCHolidays(t *testing.T) {
	// Verify all DC legal holidays including observed shifts and cross-year New Year's Day.
	holidayChecks := []struct {
		date        string
		wantHoliday bool
	}{
		{"2026-01-01", true},  // New Year's Day (Thu)
		{"2026-01-19", true},  // MLK Day (3rd Mon of Jan 2026)
		{"2026-02-16", true},  // Washington's Birthday (3rd Mon of Feb 2026)
		{"2026-04-16", true},  // DC Emancipation Day (Thu)
		{"2026-05-25", true},  // Memorial Day (last Mon of May 2026)
		{"2026-06-19", true},  // Juneteenth (Fri)
		{"2026-07-03", true},  // Independence Day observed (Jul 4 is Sat)
		{"2026-07-04", true},  // Independence Day actual (Sat)
		{"2026-09-07", true},  // Labor Day (1st Mon of Sep 2026)
		{"2026-10-12", true},  // Columbus Day (2nd Mon of Oct 2026)
		{"2026-11-11", true},  // Veterans Day (Wed)
		{"2026-11-26", true},  // Thanksgiving (4th Thu of Nov 2026)
		{"2026-12-25", true},  // Christmas Day (Fri)
		{"2027-12-31", true},  // New Year's Day 2028 observed on Fri Dec 31 (2028-01-01 is Sat)
		{"2028-04-17", true},  // DC Emancipation Day observed (2028-04-16 is Sun)
		{"2022-04-15", true},  // DC Emancipation Day observed (2022-04-16 is Sat)
		{"2029-01-15", true},  // MLK Day (3rd Mon of Jan 2029)
		{"2029-01-20", true},  // Inauguration Day (Sat)
		{"2029-01-19", false}, // Inauguration Day on Sat is NOT moved to Fri
		{"2026-06-15", false}, // Ordinary Monday
		{"2028-04-18", false}, // Tuesday after DC Emancipation Day observed
		{"2029-01-16", false}, // Tuesday after MLK Day
	}
	for _, hc := range holidayChecks {
		d, err := time.Parse(time.DateOnly, hc.date)
		if err != nil {
			t.Fatalf("parse %s: %v", hc.date, err)
		}
		got, name := isDCLegalHoliday(d)
		if got != hc.wantHoliday {
			t.Errorf("isDCLegalHoliday(%s) = (%v, %q), want %v", hc.date, got, name, hc.wantHoliday)
		}
	}

	// Worked Case 3 across [2026-01-01, 2029-12-31] (1460 days <= 1827).
	items, err := statutoryEstimatedTaxDeadlines("2026-01-01", "2029-12-31", "2026-06-15", nil)
	if err != nil {
		t.Fatalf("statutoryEstimatedTaxDeadlines: %v", err)
	}
	byID := make(map[string]HouseholdDeadlineItem, len(items))
	for _, item := range items {
		byID[item.ID] = item
		if item.Category != DeadlineCategoryEstimatedTax {
			t.Errorf("item %s category = %q, want estimated_tax", item.ID, item.Category)
		}
		if _, known := item.Amount.Value(); known {
			t.Errorf("item %s amount should be unknown when callback is nil", item.ID)
		}
	}

	// 2026 Q2: Monday 2026-06-15 stays 2026-06-15, status due_today.
	q2_2026, ok := byID["estimated-tax:2026-q2"]
	if !ok {
		t.Fatal("missing estimated-tax:2026-q2")
	}
	if q2_2026.DueDate != "2026-06-15" || q2_2026.StatutoryDate != "" {
		t.Fatalf("2026 Q2 = (due=%s, statutory=%s), want (2026-06-15, '')", q2_2026.DueDate, q2_2026.StatutoryDate)
	}
	if q2_2026.Status != DeadlineStatusDueToday || q2_2026.Severity != DeadlineSeverityWarning {
		t.Fatalf("2026 Q2 status/severity = (%s, %s), want (due_today, warning)", q2_2026.Status, q2_2026.Severity)
	}

	// 2026 Q1: 2026-04-15 is overdue relative to asOf 2026-06-15 -> critical.
	q1_2026 := byID["estimated-tax:2026-q1"]
	if q1_2026.DueDate != "2026-04-15" || q1_2026.Status != DeadlineStatusOverdue || q1_2026.Severity != DeadlineSeverityCritical {
		t.Fatalf("2026 Q1 = (due=%s, status=%s, sev=%s), want (2026-04-15, overdue, critical)", q1_2026.DueDate, q1_2026.Status, q1_2026.Severity)
	}

	// 2027 Q4: 2028-01-15 (Sat) + Sun + 2028-01-17 (Mon MLK Day) -> 2028-01-18 (Tue).
	q4_2027, ok := byID["estimated-tax:2027-q4"]
	if !ok {
		t.Fatal("missing estimated-tax:2027-q4")
	}
	if q4_2027.DueDate != "2028-01-18" || q4_2027.StatutoryDate != "2028-01-15" || q4_2027.TaxYear != 2027 {
		t.Fatalf("2027 Q4 = (due=%s, statutory=%s, taxYear=%d), want (2028-01-18, 2028-01-15, 2027)", q4_2027.DueDate, q4_2027.StatutoryDate, q4_2027.TaxYear)
	}

	// Worked Case 3: 2028 Q1: 2028-04-15 (Sat) + Sun + 2028-04-17 (Mon DC Emancipation Day observed) -> 2028-04-18.
	q1_2028, ok := byID["estimated-tax:2028-q1"]
	if !ok {
		t.Fatal("missing estimated-tax:2028-q1")
	}
	if q1_2028.DueDate != "2028-04-18" || q1_2028.StatutoryDate != "2028-04-15" || q1_2028.Subtype != DeadlineSubtypeEstimatedTaxQ1 {
		t.Fatalf("2028 Q1 = (due=%s, statutory=%s, subtype=%s), want (2028-04-18, 2028-04-15, estimated_tax_q1)", q1_2028.DueDate, q1_2028.StatutoryDate, q1_2028.Subtype)
	}

	// Worked Case 3: 2028 Q4: 2029-01-15 (Mon MLK Day) -> 2029-01-16.
	q4_2028, ok := byID["estimated-tax:2028-q4"]
	if !ok {
		t.Fatal("missing estimated-tax:2028-q4")
	}
	if q4_2028.DueDate != "2029-01-16" || q4_2028.StatutoryDate != "2029-01-15" || q4_2028.TaxYear != 2028 {
		t.Fatalf("2028 Q4 = (due=%s, statutory=%s, taxYear=%d), want (2029-01-16, 2029-01-15, 2028)", q4_2028.DueDate, q4_2028.StatutoryDate, q4_2028.TaxYear)
	}

	// 2029 Q1: 2029-04-15 (Sun) + 2029-04-16 (Mon DC Emancipation Day) -> 2029-04-17.
	q1_2029, ok := byID["estimated-tax:2029-q1"]
	if !ok {
		t.Fatal("missing estimated-tax:2029-q1")
	}
	if q1_2029.DueDate != "2029-04-17" || q1_2029.StatutoryDate != "2029-04-15" {
		t.Fatalf("2029 Q1 = (due=%s, statutory=%s), want (2029-04-17, 2029-04-15)", q1_2029.DueDate, q1_2029.StatutoryDate)
	}

	// Friday Emancipation Day observation: 2022-04-15 (Fri, Apr 16 Sat) -> 2022-04-18 (Mon).
	items2022, err := statutoryEstimatedTaxDeadlines("2022-04-01", "2022-04-30", "2022-04-01", func(taxYear, quarter int) Balance {
		return KnownBalance(USDFromCents(250000))
	})
	if err != nil {
		t.Fatalf("statutoryEstimatedTaxDeadlines 2022: %v", err)
	}
	if len(items2022) != 1 || items2022[0].DueDate != "2022-04-18" || items2022[0].StatutoryDate != "2022-04-15" {
		t.Fatalf("2022 Q1 = %+v, want dueDate 2022-04-18 shifted from 2022-04-15", items2022)
	}
	amt, known := items2022[0].Amount.Value()
	if !known || amt.Cents() != 250000 {
		t.Fatalf("2022 Q1 amount = (%v, %v), want $2,500.00", amt, known)
	}
}

func TestHouseholdDeadlinesStatutoryRMDSecure20(t *testing.T) {
	// Verify SECURE 2.0 §107 beginning ages across all 3 statutory cohorts.
	ageCases := []struct {
		birthYear int
		wantAge   int
	}{
		{1945, 72},
		{1950, 72},
		{1951, 73},
		{1953, 73},
		{1954, 73},
		{1959, 73},
		{1960, 75},
		{1985, 75},
	}
	for _, tc := range ageCases {
		if got := rmdBeginningAge(tc.birthYear); got != tc.wantAge {
			t.Errorf("rmdBeginningAge(%d) = %d, want %d", tc.birthYear, got, tc.wantAge)
		}
	}

	// Verify Table III divisors (reusing specialist Table III for 73..120 + age 72 = 27.4).
	divisorCases := []struct {
		age        int
		wantTenths int64
		wantOK     bool
	}{
		{71, 0, false},
		{72, 274, true},
		{73, 265, true},
		{74, 255, true},
		{75, 246, true},
		{120, 20, true},
		{125, 20, true},
	}
	for _, tc := range divisorCases {
		got, ok := rmdUniformDivisorTenths(tc.age)
		if ok != tc.wantOK || got != tc.wantTenths {
			t.Errorf("rmdUniformDivisorTenths(%d) = (%d, %v), want (%d, %v)", tc.age, got, ok, tc.wantTenths, tc.wantOK)
		}
	}

	// Worked Case 3: Owner born 1953-06-10 with $265,000.00 on 2025-12-31.
	owner1953 := []statutoryRMDAccountInput{
		{
			AccountID:      "ira-1",
			AccountName:    "Traditional IRA",
			OwnerID:        "alex",
			OwnerBirthDate: "1953-06-10",
			PriorDec31Balances: map[int]Balance{
				2025: KnownBalance(USDFromCents(26500000)), // $265,000.00
			},
		},
	}
	rmds1953, err := statutoryRMDDeadlines("2026-01-01", "2027-12-31", "2026-06-15", owner1953)
	if err != nil {
		t.Fatalf("statutoryRMDDeadlines 1953: %v", err)
	}
	if len(rmds1953) != 2 {
		t.Fatalf("expected 2 RMD deadlines in 2026..2027 for 1953-06-10 owner, got %d: %+v", len(rmds1953), rmds1953)
	}
	first := rmds1953[0]
	if first.DueDate != "2027-04-01" || first.Subtype != DeadlineSubtypeFirstYearRBD || first.TaxYear != 2026 {
		t.Fatalf("first RMD = (due=%s, subtype=%s, taxYear=%d), want (2027-04-01, first_year_rbd, 2026)", first.DueDate, first.Subtype, first.TaxYear)
	}
	firstAmt, firstKnown := first.Amount.Value()
	if !firstKnown || firstAmt.Cents() != 1000000 {
		t.Fatalf("first RMD amount = (%s, known=%v), want $10,000.00", firstAmt.String(), firstKnown)
	}
	second := rmds1953[1]
	if second.DueDate != "2027-12-31" || second.Subtype != DeadlineSubtypeAnnualRMD || second.TaxYear != 2027 {
		t.Fatalf("second RMD = (due=%s, subtype=%s, taxYear=%d), want (2027-12-31, annual_rmd, 2027)", second.DueDate, second.Subtype, second.TaxYear)
	}
	if _, known := second.Amount.Value(); known {
		t.Fatal("second RMD amount should remain unknown when 2026-12-31 balance is absent")
	}

	// Adjacent boundary: Owner born 1954-06-10 -> ZERO 2026 deadlines; first RBD is 2028-04-01.
	owner1954 := []statutoryRMDAccountInput{
		{
			AccountID:      "ira-2",
			OwnerID:        "sam",
			OwnerBirthDate: "1954-06-10",
		},
	}
	rmds1954_2026, err := statutoryRMDDeadlines("2026-01-01", "2026-12-31", "2026-06-15", owner1954)
	if err != nil {
		t.Fatalf("statutoryRMDDeadlines 1954 (2026): %v", err)
	}
	if len(rmds1954_2026) != 0 {
		t.Fatalf("expected 0 RMD deadlines in 2026 for 1954-06-10 owner, got %+v", rmds1954_2026)
	}
	rmds1954_2028, err := statutoryRMDDeadlines("2026-01-01", "2028-12-31", "2026-06-15", owner1954)
	if err != nil {
		t.Fatalf("statutoryRMDDeadlines 1954 (2026..2028): %v", err)
	}
	if len(rmds1954_2028) != 2 {
		t.Fatalf("expected 2 RMD deadlines in 2026..2028 for 1954-06-10 owner, got %d", len(rmds1954_2028))
	}
	if rmds1954_2028[0].DueDate != "2028-04-01" || rmds1954_2028[0].Subtype != DeadlineSubtypeFirstYearRBD || rmds1954_2028[0].TaxYear != 2027 {
		t.Fatalf("1954 first RBD = %+v, want 2028-04-01 first_year_rbd for 2027", rmds1954_2028[0])
	}
	if rmds1954_2028[1].DueDate != "2028-12-31" || rmds1954_2028[1].Subtype != DeadlineSubtypeAnnualRMD || rmds1954_2028[1].TaxYear != 2028 {
		t.Fatalf("1954 second RMD = %+v, want 2028-12-31 annual_rmd for 2028", rmds1954_2028[1])
	}

	// Age-72 cohort (born 1950): first RBD 2023-04-01 for distYear 2022 (prior Dec 31 = 2021)
	// with divisor 27.4 ($274,000 / 27.4 = $10,000.00).
	rmds1950, err := statutoryRMDDeadlines("2023-01-01", "2023-12-31", "2023-01-01", []statutoryRMDAccountInput{
		{
			AccountID:          "ira-1950",
			OwnerID:            "lee",
			OwnerBirthDate:     "1950-05-01",
			PriorDec31Balances: map[int]Balance{2021: KnownBalance(USDFromCents(27400000)), 2022: KnownBalance(USDFromCents(0))},
		},
	})
	if err != nil {
		t.Fatalf("statutoryRMDDeadlines 1950: %v", err)
	}
	if len(rmds1950) != 2 || rmds1950[0].DueDate != "2023-04-01" || rmds1950[0].Subtype != DeadlineSubtypeFirstYearRBD {
		t.Fatalf("1950 cohort RMDs = %+v", rmds1950)
	}
	if amt, ok := rmds1950[0].Amount.Value(); !ok || amt.Cents() != 1000000 {
		t.Fatalf("1950 first RBD amount = (%s, %v), want $10,000.00", amt.String(), ok)
	}
	if amt, ok := rmds1950[1].Amount.Value(); !ok || amt.Cents() != 0 {
		t.Fatalf("1950 second RMD known $0.00 = (%s, %v), want known $0.00", amt.String(), ok)
	}

	// Age-75 cohort (born 1960): first RBD 2036-04-01 with divisor 24.6 ($246,000 / 24.6 = $10,000.00) and known $0.00 preserved.
	rmds1960, err := statutoryRMDDeadlines("2035-01-01", "2036-12-31", "2035-01-01", []statutoryRMDAccountInput{
		{
			AccountID:      "ira-1960",
			OwnerID:        "morgan",
			OwnerBirthDate: "1960-01-01",
			PriorDec31Balances: map[int]Balance{
				2034: KnownBalance(USDFromCents(24600000)),
				2035: KnownBalance(USDFromCents(0)),
			},
		},
	})
	if err != nil {
		t.Fatalf("statutoryRMDDeadlines 1960: %v", err)
	}
	if len(rmds1960) != 2 {
		t.Fatalf("expected 2 RMD deadlines in 2035..2036 for 1960 owner, got %d", len(rmds1960))
	}
	if rmds1960[0].DueDate != "2036-04-01" || rmds1960[0].Subtype != DeadlineSubtypeFirstYearRBD {
		t.Fatalf("1960 first RBD = %+v", rmds1960[0])
	}
	if amt, ok := rmds1960[0].Amount.Value(); !ok || amt.Cents() != 1000000 {
		t.Fatalf("1960 first RBD amount = (%s, %v), want $10,000.00", amt.String(), ok)
	}
	if amt, ok := rmds1960[1].Amount.Value(); !ok || amt.Cents() != 0 {
		t.Fatalf("1960 second RMD known $0.00 = (%s, %v), want known $0.00", amt.String(), ok)
	}
}

func TestHouseholdDeadlinesStatutoryOpenEnrollment(t *testing.T) {
	// Without any known owners: ACA cutoffs only, zero Medicare AEP.
	acaOnly, err := statutoryOpenEnrollmentDeadlines("2026-01-01", "2027-01-31", "2026-06-15", nil)
	if err != nil {
		t.Fatalf("statutoryOpenEnrollmentDeadlines no owners: %v", err)
	}
	wantACA := []struct {
		dueDate string
		subtype string
		taxYear int
	}{
		{"2026-01-15", DeadlineSubtypeACAFinalClose, 2026},
		{"2026-12-15", DeadlineSubtypeACAJan1CoverageCutoff, 2027},
		{"2027-01-15", DeadlineSubtypeACAFinalClose, 2027},
	}
	if len(acaOnly) != len(wantACA) {
		t.Fatalf("ACA-only count = %d, want %d: %+v", len(acaOnly), len(wantACA), acaOnly)
	}
	for i, w := range wantACA {
		if acaOnly[i].DueDate != w.dueDate || acaOnly[i].Subtype != w.subtype || acaOnly[i].TaxYear != w.taxYear {
			t.Errorf("acaOnly[%d] = (%s, %s, %d), want (%s, %s, %d)",
				i, acaOnly[i].DueDate, acaOnly[i].Subtype, acaOnly[i].TaxYear, w.dueDate, w.subtype, w.taxYear)
		}
	}

	// Owner born 1963-06-01 attains age 63 in 2026 (NO Medicare AEP in 2026) and age 64 in 2027 (Medicare AEP 2027-12-07).
	boundaryOwners := []RMDOwnerInput{{ID: "taylor", BirthDate: "1963-06-01"}}
	withBoundary, err := statutoryOpenEnrollmentDeadlines("2026-01-01", "2027-12-31", "2026-06-15", boundaryOwners)
	if err != nil {
		t.Fatalf("statutoryOpenEnrollmentDeadlines boundary owner: %v", err)
	}
	var medicareDates []string
	for _, item := range withBoundary {
		if item.Subtype == DeadlineSubtypeMedicareAEP {
			medicareDates = append(medicareDates, item.DueDate)
		}
	}
	if !slices.Equal(medicareDates, []string{"2027-12-07"}) {
		t.Fatalf("Medicare AEP dates for 1963-06-01 owner = %v, want [2027-12-07]", medicareDates)
	}

	// Multiple owners both >= 64 emit a single household Medicare AEP deadline per year.
	seniorCouple := []RMDOwnerInput{
		{ID: "alex", BirthDate: "1953-06-10"},
		{ID: "jordan", BirthDate: "1955-08-20"},
	}
	withCouple, err := statutoryOpenEnrollmentDeadlines("2026-12-01", "2026-12-31", "2026-12-01", seniorCouple)
	if err != nil {
		t.Fatalf("statutoryOpenEnrollmentDeadlines senior couple: %v", err)
	}
	if len(withCouple) != 2 {
		t.Fatalf("expected 2 Dec 2026 deadlines (Medicare Dec 7 + ACA Dec 15), got %d: %+v", len(withCouple), withCouple)
	}
	if withCouple[0].DueDate != "2026-12-07" || withCouple[0].Subtype != DeadlineSubtypeMedicareAEP {
		t.Fatalf("first Dec 2026 deadline = %+v, want 2026-12-07 medicare_aep", withCouple[0])
	}
	if withCouple[1].DueDate != "2026-12-15" || withCouple[1].Subtype != DeadlineSubtypeACAJan1CoverageCutoff {
		t.Fatalf("second Dec 2026 deadline = %+v, want 2026-12-15 aca_jan1_coverage_cutoff", withCouple[1])
	}
}

func TestHouseholdDeadlinesStatutorySortingComparator(t *testing.T) {
	unsorted := []HouseholdDeadlineItem{
		{ID: "b", Category: DeadlineCategoryBudgetBill, DueDate: "2026-06-15", Status: DeadlineStatusUpcoming, Severity: DeadlineSeverityInfo, Title: "info b"},
		{ID: "a", Category: DeadlineCategoryBudgetBill, DueDate: "2026-06-15", Status: DeadlineStatusUpcoming, Severity: DeadlineSeverityInfo, Title: "info a"},
		{ID: "w2", Category: DeadlineCategoryOpenEnrollment, DueDate: "2026-06-15", Status: DeadlineStatusUpcoming, Severity: DeadlineSeverityWarning, Title: "warn open"},
		{ID: "w1", Category: DeadlineCategoryEstimatedTax, DueDate: "2026-06-15", Status: DeadlineStatusUpcoming, Severity: DeadlineSeverityWarning, Title: "warn tax"},
		{ID: "c1", Category: DeadlineCategoryRMD, DueDate: "2026-06-15", Status: DeadlineStatusUpcoming, Severity: DeadlineSeverityCritical, Title: "crit rmd"},
		{ID: "early", Category: DeadlineCategoryEstateReview, DueDate: "2026-06-14", Status: DeadlineStatusOverdue, Severity: DeadlineSeverityInfo, Title: "earlier date"},
	}

	res := buildHouseholdDeadlinesResult("2026-06-01", "2026-06-30", "2026-06-15", unsorted, nil)
	wantOrder := []string{"early", "c1", "w1", "w2", "a", "b"}
	gotOrder := make([]string, len(res.Deadlines))
	for i, item := range res.Deadlines {
		gotOrder[i] = item.ID
	}
	if !slices.Equal(gotOrder, wantOrder) {
		t.Fatalf("sorted IDs = %v, want %v", gotOrder, wantOrder)
	}
	if !res.Complete || res.Count != 6 || res.OverdueCount != 1 || res.CriticalCount != 1 {
		t.Fatalf("result summary = (complete=%v, count=%d, overdue=%d, critical=%d), want (true, 6, 1, 1)",
			res.Complete, res.Count, res.OverdueCount, res.CriticalCount)
	}
	// Verify countsByCategory is sorted ascending by category.
	wantCatCounts := []DeadlineCategoryCount{
		{Category: DeadlineCategoryBudgetBill, Count: 2},
		{Category: DeadlineCategoryEstateReview, Count: 1},
		{Category: DeadlineCategoryEstimatedTax, Count: 1},
		{Category: DeadlineCategoryOpenEnrollment, Count: 1},
		{Category: DeadlineCategoryRMD, Count: 1},
	}
	if !slices.Equal(res.CountsByCategory, wantCatCounts) {
		t.Fatalf("CountsByCategory = %+v, want %+v", res.CountsByCategory, wantCatCounts)
	}
}
