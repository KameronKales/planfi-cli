package planning

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
)

func validSampleInsurancePolicy(kind InsurancePolicyKind) InsurancePolicy {
	p := InsurancePolicy{
		ID:                "pol-" + strings.ReplaceAll(string(kind), "_", "-"),
		Kind:              kind,
		Carrier:           "  Synthetic Mutual Life  ",
		PolicyNumber:      "  POL-2026-004819  ",
		EmployerSponsored: false,
		InsuredEntityID:   "person-alex",
		OwnerEntityID:     "trust-family",
		LinkedAssetRef:    "property:primary-home",
		LinkedExpenseID:   "expense-life-premium",
		CoverageAmount:    USDFromCents(100_000_000), // $1,000,000.00
		Deductible:        USDFromCents(0),
		AnnualPremium:     USDFromCents(145_025), // $1,450.25
		RenewalDate:       "2026-10-01",
		Beneficiaries: &PolicyBeneficiaries{
			Primary: []PolicyBeneficiaryShare{
				{EntityID: "person-jordan", Bps: 6000},
				{EntityID: "person-casey", Bps: 4000},
			},
			Contingent: []PolicyBeneficiaryShare{
				{EntityID: "trust-family", Bps: 5000},
				{EntityID: "person-morgan", Bps: 5000},
			},
		},
		DocumentRefIDs: []string{"doc-dec-b", "doc-dec-a"},
	}
	if kind == InsurancePolicyTermLife {
		p.TermEndDate = "2041-10-01"
	}
	return p
}

func TestInsurancePolicyKindsCanonicalAndRoundTrip(t *testing.T) {
	t.Parallel()

	kinds := []struct {
		kind          InsurancePolicyKind
		requiresHuman bool
	}{
		{InsurancePolicyTermLife, true},
		{InsurancePolicyPermLife, true},
		{InsurancePolicyDisability, true},
		{InsurancePolicyUmbrella, false},
		{InsurancePolicyHome, false},
		{InsurancePolicyAuto, false},
		{InsurancePolicyLTC, true},
	}

	for _, tc := range kinds {
		if !tc.kind.IsValid() {
			t.Fatalf("expected kind %q to be valid", tc.kind)
		}
		if tc.kind.String() != string(tc.kind) {
			t.Fatalf("kind %q String() = %q", tc.kind, tc.kind.String())
		}
		if tc.kind.RequiresPersonInsured() != tc.requiresHuman {
			t.Fatalf("kind %q RequiresPersonInsured() = %v, want %v", tc.kind, tc.kind.RequiresPersonInsured(), tc.requiresHuman)
		}

		policy := validSampleInsurancePolicy(tc.kind)
		canon, err := policy.Canonical()
		if err != nil {
			t.Fatalf("kind %q: unexpected Canonical error: %v", tc.kind, err)
		}
		if canon.Carrier != "Synthetic Mutual Life" {
			t.Fatalf("kind %q: got trimmed carrier %q", tc.kind, canon.Carrier)
		}
		if canon.PolicyNumber != "POL-2026-004819" {
			t.Fatalf("kind %q: got trimmed policyNumber %q", tc.kind, canon.PolicyNumber)
		}
		if !slices.Equal(canon.DocumentRefIDs, []string{"doc-dec-a", "doc-dec-b"}) {
			t.Fatalf("kind %q: got documentRefIds %v", tc.kind, canon.DocumentRefIDs)
		}
		wantPrimary := []PolicyBeneficiaryShare{
			{EntityID: "person-casey", Bps: 4000},
			{EntityID: "person-jordan", Bps: 6000},
		}
		wantContingent := []PolicyBeneficiaryShare{
			{EntityID: "person-morgan", Bps: 5000},
			{EntityID: "trust-family", Bps: 5000},
		}
		if !slices.Equal(canon.Beneficiaries.Primary, wantPrimary) {
			t.Fatalf("kind %q: primary beneficiaries not canonicalized: %+v", tc.kind, canon.Beneficiaries.Primary)
		}
		if !slices.Equal(canon.Beneficiaries.Contingent, wantContingent) {
			t.Fatalf("kind %q: contingent beneficiaries not canonicalized: %+v", tc.kind, canon.Beneficiaries.Contingent)
		}

		// Mutate caller memory to verify Canonical returned a deep copy.
		policy.Beneficiaries.Primary[0].EntityID = "mutated"
		policy.Beneficiaries.Contingent[0].EntityID = "mutated"
		policy.DocumentRefIDs[0] = "mutated"
		if canon.Beneficiaries.Primary[0].EntityID != "person-casey" ||
			canon.Beneficiaries.Contingent[0].EntityID != "person-morgan" ||
			canon.DocumentRefIDs[0] != "doc-dec-a" {
			t.Fatalf("kind %q: canonical copy aliased caller memory", tc.kind)
		}

		ref, err := canon.Ref()
		if err != nil {
			t.Fatalf("kind %q: Ref failed: %v", tc.kind, err)
		}
		wantRef := AssetRef("policy:" + canon.ID)
		if ref != wantRef {
			t.Fatalf("kind %q: Ref() = %q, want %q", tc.kind, ref, wantRef)
		}

		raw, err := json.Marshal(canon)
		if err != nil {
			t.Fatalf("kind %q: marshal failed: %v", tc.kind, err)
		}
		if !strings.Contains(string(raw), `"employerSponsored":false`) {
			t.Fatalf("kind %q: expected explicit employerSponsored:false in JSON, got %s", tc.kind, raw)
		}
		if !strings.Contains(string(raw), `"deductible":{"currency":"USD","amount":"0.00"}`) {
			t.Fatalf("kind %q: expected observable $0.00 deductible in JSON, got %s", tc.kind, raw)
		}

		var roundTrip InsurancePolicy
		if err := json.Unmarshal(raw, &roundTrip); err != nil {
			t.Fatalf("kind %q: unmarshal failed: %v", tc.kind, err)
		}
		if err := roundTrip.Validate(); err != nil {
			t.Fatalf("kind %q: round-trip Validate failed: %v", tc.kind, err)
		}
		if roundTrip.CoverageAmount.Cents() != 100_000_000 ||
			roundTrip.Deductible.Cents() != 0 ||
			roundTrip.AnnualPremium.Cents() != 145_025 {
			t.Fatalf("kind %q: USD round-trip mismatch: %+v", tc.kind, roundTrip)
		}

		// Verify C0 VersionedEnvelope[InsurancePolicy] encode/decode parity.
		env := VersionedEnvelope[InsurancePolicy]{
			SchemaVersion: InsurancePolicySchemaVersion,
			Revision:      RevisionFromInt64(1),
			Status:        EnvelopeStatusActive,
			EffectiveAt:   "2026-06-01",
			RecordedAt:    "2026-06-01T12:00:00Z",
			Payload:       canon,
		}
		encoded, err := EncodeEnvelope(env)
		if err != nil {
			t.Fatalf("kind %q: EncodeEnvelope failed: %v", tc.kind, err)
		}
		decoded, err := DecodeVersioned[InsurancePolicy](encoded, InsurancePolicySchemaVersion, nil)
		if err != nil {
			t.Fatalf("kind %q: DecodeVersioned failed: %v", tc.kind, err)
		}
		if decoded.Payload.ID != canon.ID || decoded.Payload.EmployerSponsored != canon.EmployerSponsored {
			t.Fatalf("kind %q: envelope round-trip mismatch: %+v", tc.kind, decoded.Payload)
		}
	}

	bad := validSampleInsurancePolicy(InsurancePolicyUmbrella)
	bad.Kind = InsurancePolicyKind("pet")
	if bad.Kind.IsValid() {
		t.Fatal("expected unknown kind to be invalid")
	}
	assertInsurancePolicyInvalidPointer(t, bad.Validate(), "/kind")
}

func TestInsurancePolicyEmployerSponsoredAndObservableZero(t *testing.T) {
	t.Parallel()

	t.Run("employerSponsored true and false always serialized explicitly", func(t *testing.T) {
		for _, sponsored := range []bool{false, true} {
			p := validSampleInsurancePolicy(InsurancePolicyDisability)
			p.EmployerSponsored = sponsored
			p.Deductible = USDFromCents(0)
			p.AnnualPremium = USDFromCents(0)
			p.Beneficiaries = nil

			canon, err := p.Canonical()
			if err != nil {
				t.Fatalf("sponsored=%v: Canonical failed: %v", sponsored, err)
			}
			raw, err := json.Marshal(canon)
			if err != nil {
				t.Fatalf("sponsored=%v: marshal failed: %v", sponsored, err)
			}
			wantFlag := fmt.Sprintf(`"employerSponsored":%t`, sponsored)
			if !strings.Contains(string(raw), wantFlag) {
				t.Fatalf("sponsored=%v: JSON missing explicit %s: %s", sponsored, wantFlag, raw)
			}
			if !strings.Contains(string(raw), `"deductible":{"currency":"USD","amount":"0.00"}`) {
				t.Fatalf("sponsored=%v: missing observable $0.00 deductible: %s", sponsored, raw)
			}
			if !strings.Contains(string(raw), `"annualPremium":{"currency":"USD","amount":"0.00"}`) {
				t.Fatalf("sponsored=%v: missing observable $0.00 annualPremium: %s", sponsored, raw)
			}

			var decoded InsurancePolicy
			if err := json.Unmarshal(raw, &decoded); err != nil {
				t.Fatalf("sponsored=%v: unmarshal failed: %v", sponsored, err)
			}
			if decoded.EmployerSponsored != sponsored {
				t.Fatalf("sponsored=%v: round-trip employerSponsored = %v", sponsored, decoded.EmployerSponsored)
			}
			if decoded.Deductible.Cents() != 0 || decoded.AnnualPremium.Cents() != 0 {
				t.Fatalf("sponsored=%v: round-trip zero USD lost: %+v", sponsored, decoded)
			}
		}
	})

	t.Run("omitted or non-boolean employerSponsored fails closed", func(t *testing.T) {
		missingFlag := `{
			"id":"group-life-1",
			"kind":"term_life",
			"carrier":"Employer Group Life",
			"policyNumber":"GRP-1001",
			"insuredEntityId":"person-alex",
			"ownerEntityId":"person-alex",
			"coverageAmount":{"currency":"USD","amount":"500000.00"},
			"deductible":{"currency":"USD","amount":"0.00"},
			"annualPremium":{"currency":"USD","amount":"0.00"},
			"renewalDate":"2026-01-01",
			"termEndDate":"2036-01-01"
		}`
		var p InsurancePolicy
		assertInsurancePolicyInvalidPointer(t, json.Unmarshal([]byte(missingFlag), &p), "/employerSponsored")

		nullFlag := strings.Replace(missingFlag, `"policyNumber":"GRP-1001",`, `"policyNumber":"GRP-1001","employerSponsored":null,`, 1)
		assertInsurancePolicyInvalidPointer(t, json.Unmarshal([]byte(nullFlag), &p), "/employerSponsored")

		strFlag := strings.Replace(missingFlag, `"policyNumber":"GRP-1001",`, `"policyNumber":"GRP-1001","employerSponsored":"true",`, 1)
		assertInsurancePolicyInvalidPointer(t, json.Unmarshal([]byte(strFlag), &p), "/employerSponsored")
	})
}

func TestInsurancePolicyAmountBoundsAndDates(t *testing.T) {
	t.Parallel()

	t.Run("boundary amounts and civil dates accepted", func(t *testing.T) {
		p := validSampleInsurancePolicy(InsurancePolicyTermLife)
		p.CoverageAmount = USDFromCents(1) // $0.01
		p.Deductible = USDFromCents(0)
		p.AnnualPremium = USDFromCents(0)
		p.RenewalDate = "1900-01-01"
		p.TermEndDate = "2199-12-31"
		if err := p.Validate(); err != nil {
			t.Fatalf("min boundary policy should pass: %v", err)
		}

		p.CoverageAmount = USDFromCents(InsurancePolicyMaxCoverageCents)
		p.RenewalDate = "2024-02-29"
		p.TermEndDate = "2000-02-29" // past expiry date allowed for expired policy tracking
		if err := p.Validate(); err != nil {
			t.Fatalf("max coverage and leap-day dates should pass: %v", err)
		}

		// Optional termEndDate accepted on non-life kinds.
		for _, kind := range []InsurancePolicyKind{
			InsurancePolicyDisability,
			InsurancePolicyUmbrella,
			InsurancePolicyHome,
			InsurancePolicyAuto,
			InsurancePolicyLTC,
		} {
			opt := validSampleInsurancePolicy(kind)
			opt.TermEndDate = ""
			if err := opt.Validate(); err != nil {
				t.Fatalf("kind %q without termEndDate failed: %v", kind, err)
			}
			opt.TermEndDate = "2030-06-30"
			if err := opt.Validate(); err != nil {
				t.Fatalf("kind %q with termEndDate failed: %v", kind, err)
			}
		}
	})

	t.Run("amount bounds and termEndDate/renewalDate violations fail with JSON pointers", func(t *testing.T) {
		cases := []struct {
			name        string
			mutate      func(*InsurancePolicy)
			wantPointer string
		}{
			{
				name:        "zero coverageAmount",
				mutate:      func(p *InsurancePolicy) { p.CoverageAmount = USDFromCents(0) },
				wantPointer: "/coverageAmount",
			},
			{
				name:        "negative coverageAmount",
				mutate:      func(p *InsurancePolicy) { p.CoverageAmount = USDFromCents(-100) },
				wantPointer: "/coverageAmount",
			},
			{
				name:        "coverageAmount over max",
				mutate:      func(p *InsurancePolicy) { p.CoverageAmount = USDFromCents(InsurancePolicyMaxCoverageCents + 1) },
				wantPointer: "/coverageAmount",
			},
			{
				name:        "negative deductible",
				mutate:      func(p *InsurancePolicy) { p.Deductible = USDFromCents(-1) },
				wantPointer: "/deductible",
			},
			{
				name:        "negative annualPremium",
				mutate:      func(p *InsurancePolicy) { p.AnnualPremium = USDFromCents(-1) },
				wantPointer: "/annualPremium",
			},
			{
				name:        "term_life missing termEndDate",
				mutate:      func(p *InsurancePolicy) { p.Kind = InsurancePolicyTermLife; p.TermEndDate = "" },
				wantPointer: "/termEndDate",
			},
			{
				name:        "perm_life with termEndDate",
				mutate:      func(p *InsurancePolicy) { p.Kind = InsurancePolicyPermLife; p.TermEndDate = "2040-01-01" },
				wantPointer: "/termEndDate",
			},
			{
				name:        "renewalDate before 1900",
				mutate:      func(p *InsurancePolicy) { p.RenewalDate = "1899-12-31" },
				wantPointer: "/renewalDate",
			},
			{
				name:        "renewalDate after 2199",
				mutate:      func(p *InsurancePolicy) { p.RenewalDate = "2200-01-01" },
				wantPointer: "/renewalDate",
			},
			{
				name:        "renewalDate non-leap Feb 29 (1900)",
				mutate:      func(p *InsurancePolicy) { p.RenewalDate = "1900-02-29" },
				wantPointer: "/renewalDate",
			},
			{
				name:        "renewalDate non-leap Feb 29 (2026)",
				mutate:      func(p *InsurancePolicy) { p.RenewalDate = "2026-02-29" },
				wantPointer: "/renewalDate",
			},
			{
				name:        "renewalDate invalid April 31",
				mutate:      func(p *InsurancePolicy) { p.RenewalDate = "2026-04-31" },
				wantPointer: "/renewalDate",
			},
			{
				name:        "renewalDate wrong separator",
				mutate:      func(p *InsurancePolicy) { p.RenewalDate = "2026/04/01" },
				wantPointer: "/renewalDate",
			},
			{
				name:        "termEndDate before 1900",
				mutate:      func(p *InsurancePolicy) { p.TermEndDate = "1899-12-31" },
				wantPointer: "/termEndDate",
			},
			{
				name:        "termEndDate after 2199",
				mutate:      func(p *InsurancePolicy) { p.TermEndDate = "2200-01-01" },
				wantPointer: "/termEndDate",
			},
			{
				name:        "termEndDate non-leap Feb 29",
				mutate:      func(p *InsurancePolicy) { p.TermEndDate = "2026-02-29" },
				wantPointer: "/termEndDate",
			},
			{
				name:        "optional kind invalid termEndDate",
				mutate:      func(p *InsurancePolicy) { p.Kind = InsurancePolicyUmbrella; p.TermEndDate = "2026-13-01" },
				wantPointer: "/termEndDate",
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				p := validSampleInsurancePolicy(InsurancePolicyTermLife)
				tc.mutate(&p)
				assertInsurancePolicyInvalidPointer(t, p.Validate(), tc.wantPointer)
			})
		}
	})
}

func TestInsurancePolicyBeneficiariesValidation(t *testing.T) {
	t.Parallel()

	t.Run("valid splits and omitted beneficiaries pass", func(t *testing.T) {
		p := validSampleInsurancePolicy(InsurancePolicyTermLife)
		p.Beneficiaries = nil
		if err := p.Validate(); err != nil {
			t.Fatalf("nil beneficiaries should be valid on term_life: %v", err)
		}

		// Three-way primary split summing to 10000 and same entity allowed in contingent.
		p.Beneficiaries = &PolicyBeneficiaries{
			Primary: []PolicyBeneficiaryShare{
				{EntityID: "person-c", Bps: 3333},
				{EntityID: "person-a", Bps: 3334},
				{EntityID: "person-b", Bps: 3333},
			},
			Contingent: []PolicyBeneficiaryShare{
				{EntityID: "person-a", Bps: 10000},
			},
		}
		canon, err := p.Canonical()
		if err != nil {
			t.Fatalf("valid 3-way split failed: %v", err)
		}
		want := []PolicyBeneficiaryShare{
			{EntityID: "person-a", Bps: 3334},
			{EntityID: "person-b", Bps: 3333},
			{EntityID: "person-c", Bps: 3333},
		}
		if !slices.Equal(canon.Beneficiaries.Primary, want) {
			t.Fatalf("got primary %+v, want %+v", canon.Beneficiaries.Primary, want)
		}
	})

	t.Run("beneficiary boundary and structural errors fail with JSON pointers", func(t *testing.T) {
		cases := []struct {
			name        string
			benef       *PolicyBeneficiaries
			wantPointer string
		}{
			{
				name:        "empty beneficiaries struct",
				benef:       &PolicyBeneficiaries{},
				wantPointer: "/beneficiaries/primary",
			},
			{
				name: "contingent without primary",
				benef: &PolicyBeneficiaries{
					Contingent: []PolicyBeneficiaryShare{{EntityID: "person-a", Bps: 10000}},
				},
				wantPointer: "/beneficiaries/primary",
			},
			{
				name: "primary sum 9999",
				benef: &PolicyBeneficiaries{
					Primary: []PolicyBeneficiaryShare{
						{EntityID: "person-a", Bps: 5000},
						{EntityID: "person-b", Bps: 4999},
					},
				},
				wantPointer: "/beneficiaries/primary",
			},
			{
				name: "primary sum 10001",
				benef: &PolicyBeneficiaries{
					Primary: []PolicyBeneficiaryShare{
						{EntityID: "person-a", Bps: 5001},
						{EntityID: "person-b", Bps: 5000},
					},
				},
				wantPointer: "/beneficiaries/primary",
			},
			{
				name: "contingent sum 9999",
				benef: &PolicyBeneficiaries{
					Primary: []PolicyBeneficiaryShare{{EntityID: "person-a", Bps: 10000}},
					Contingent: []PolicyBeneficiaryShare{
						{EntityID: "person-b", Bps: 4999},
						{EntityID: "person-c", Bps: 5000},
					},
				},
				wantPointer: "/beneficiaries/contingent",
			},
			{
				name: "contingent sum 10001",
				benef: &PolicyBeneficiaries{
					Primary: []PolicyBeneficiaryShare{{EntityID: "person-a", Bps: 10000}},
					Contingent: []PolicyBeneficiaryShare{
						{EntityID: "person-b", Bps: 5001},
						{EntityID: "person-c", Bps: 5000},
					},
				},
				wantPointer: "/beneficiaries/contingent",
			},
			{
				name: "duplicate primary entityId",
				benef: &PolicyBeneficiaries{
					Primary: []PolicyBeneficiaryShare{
						{EntityID: "person-a", Bps: 5000},
						{EntityID: "person-a", Bps: 5000},
					},
				},
				wantPointer: "/beneficiaries/primary/1/entityId",
			},
			{
				name: "duplicate contingent entityId",
				benef: &PolicyBeneficiaries{
					Primary: []PolicyBeneficiaryShare{{EntityID: "person-a", Bps: 10000}},
					Contingent: []PolicyBeneficiaryShare{
						{EntityID: "person-b", Bps: 5000},
						{EntityID: "person-b", Bps: 5000},
					},
				},
				wantPointer: "/beneficiaries/contingent/1/entityId",
			},
			{
				name: "zero bps share",
				benef: &PolicyBeneficiaries{
					Primary: []PolicyBeneficiaryShare{
						{EntityID: "person-a", Bps: 10000},
						{EntityID: "person-b", Bps: 0},
					},
				},
				wantPointer: "/beneficiaries/primary/1/bps",
			},
			{
				name: "negative bps share",
				benef: &PolicyBeneficiaries{
					Primary: []PolicyBeneficiaryShare{
						{EntityID: "person-a", Bps: 10000},
						{EntityID: "person-b", Bps: -1},
					},
				},
				wantPointer: "/beneficiaries/primary/1/bps",
			},
			{
				name: "over-max single bps share",
				benef: &PolicyBeneficiaries{
					Primary: []PolicyBeneficiaryShare{
						{EntityID: "person-a", Bps: 10001},
					},
				},
				wantPointer: "/beneficiaries/primary/0/bps",
			},
			{
				name: "blank entityId",
				benef: &PolicyBeneficiaries{
					Primary: []PolicyBeneficiaryShare{
						{EntityID: "  ", Bps: 10000},
					},
				},
				wantPointer: "/beneficiaries/primary/0/entityId",
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				p := validSampleInsurancePolicy(InsurancePolicyTermLife)
				p.Beneficiaries = tc.benef
				assertInsurancePolicyInvalidPointer(t, p.Validate(), tc.wantPointer)
			})
		}

		// JSON non-integer bps and empty {} object checks.
		rawFloatBps := `{
			"id":"term-1","kind":"term_life","carrier":"Carrier","policyNumber":"POL-1",
			"employerSponsored":false,"insuredEntityId":"person-a","ownerEntityId":"person-a",
			"coverageAmount":{"currency":"USD","amount":"500000.00"},
			"deductible":{"currency":"USD","amount":"0.00"},
			"annualPremium":{"currency":"USD","amount":"600.00"},
			"renewalDate":"2026-01-01","termEndDate":"2040-01-01",
			"beneficiaries":{"primary":[{"entityId":"person-b","bps":5000.5}]}
		}`
		var decoded InsurancePolicy
		assertInsurancePolicyInvalidPointer(t, json.Unmarshal([]byte(rawFloatBps), &decoded), "/beneficiaries/primary/0/bps")

		rawEmptyBenef := strings.Replace(rawFloatBps, `"primary":[{"entityId":"person-b","bps":5000.5}]`, "", 1)
		if err := json.Unmarshal([]byte(rawEmptyBenef), &decoded); err != nil {
			t.Fatalf("empty beneficiaries object should decode before Validate: %v", err)
		}
		assertInsurancePolicyInvalidPointer(t, decoded.Validate(), "/beneficiaries/primary")
	})
}

func TestInsurancePolicyLinkedAssetRefAndFields(t *testing.T) {
	t.Parallel()

	t.Run("linkedAssetRef allowed and rejected prefixes", func(t *testing.T) {
		for _, okRef := range []string{
			"",
			"property:primary-home",
			"property:main%20home",
			"other:classic-car",
			"account:brokerage-main",
			"grant:rsu-2026",
		} {
			p := validSampleInsurancePolicy(InsurancePolicyHome)
			p.LinkedAssetRef = okRef
			if err := p.Validate(); err != nil {
				t.Fatalf("linkedAssetRef %q should be valid: %v", okRef, err)
			}
		}

		for _, badRef := range []string{
			"policy:other-policy",
			"entity:person-alex",
			"doc:dec-2026",
			"property:",
			"property:bad%2fslash",
			"unknown:item-1",
			"no-colon",
			"property:a:b",
		} {
			p := validSampleInsurancePolicy(InsurancePolicyHome)
			p.LinkedAssetRef = badRef
			assertInsurancePolicyInvalidPointer(t, p.Validate(), "/linkedAssetRef")
		}
	})

	t.Run("id, carrier, policyNumber, entities, linkedExpenseId, and documentRefIds limits", func(t *testing.T) {
		for _, okID := range []string{"a", "0", "term-life_1.0", strings.Repeat("a", 64)} {
			if err := ValidateInsurancePolicyID(okID); err != nil {
				t.Fatalf("expected ID %q valid: %v", okID, err)
			}
		}
		for _, badID := range []string{"", "TermLife", "-bad", "_bad", ".bad", "a/b", "a:b", "a b", strings.Repeat("a", 65)} {
			if err := ValidateInsurancePolicyID(badID); !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("expected ID %q invalid, got %v", badID, err)
			}
			p := validSampleInsurancePolicy(InsurancePolicyAuto)
			p.ID = badID
			assertInsurancePolicyInvalidPointer(t, p.Validate(), "/id")
			if _, err := p.Ref(); !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("expected Ref() invalid for bad ID %q, got %v", badID, err)
			}
		}

		// Carrier byte limits and control chars.
		p := validSampleInsurancePolicy(InsurancePolicyAuto)
		p.Carrier = strings.Repeat("C", 120)
		if err := p.Validate(); err != nil {
			t.Fatalf("120-byte carrier should pass: %v", err)
		}
		p.Carrier = strings.Repeat("C", 121)
		assertInsurancePolicyInvalidPointer(t, p.Validate(), "/carrier")
		p.Carrier = "   "
		assertInsurancePolicyInvalidPointer(t, p.Validate(), "/carrier")
		p.Carrier = "Carrier\nName"
		assertInsurancePolicyInvalidPointer(t, p.Validate(), "/carrier")
		p.Carrier = string([]byte{0xff, 0xfe})
		assertInsurancePolicyInvalidPointer(t, p.Validate(), "/carrier")

		// PolicyNumber byte limits and control chars.
		p = validSampleInsurancePolicy(InsurancePolicyAuto)
		p.PolicyNumber = strings.Repeat("P", 80)
		if err := p.Validate(); err != nil {
			t.Fatalf("80-byte policyNumber should pass: %v", err)
		}
		p.PolicyNumber = strings.Repeat("P", 81)
		assertInsurancePolicyInvalidPointer(t, p.Validate(), "/policyNumber")
		p.PolicyNumber = "   "
		assertInsurancePolicyInvalidPointer(t, p.Validate(), "/policyNumber")
		p.PolicyNumber = "POL-123\t456"
		assertInsurancePolicyInvalidPointer(t, p.Validate(), "/policyNumber")
		p.PolicyNumber = string([]byte{0xff, 0xfe})
		assertInsurancePolicyInvalidPointer(t, p.Validate(), "/policyNumber")

		// InsuredEntityID, OwnerEntityID, LinkedExpenseID validation.
		p = validSampleInsurancePolicy(InsurancePolicyAuto)
		p.InsuredEntityID = " person-alex "
		assertInsurancePolicyInvalidPointer(t, p.Validate(), "/insuredEntityId")

		p = validSampleInsurancePolicy(InsurancePolicyAuto)
		p.OwnerEntityID = ""
		assertInsurancePolicyInvalidPointer(t, p.Validate(), "/ownerEntityId")

		p = validSampleInsurancePolicy(InsurancePolicyAuto)
		p.LinkedExpenseID = "exp\n1"
		assertInsurancePolicyInvalidPointer(t, p.Validate(), "/linkedExpenseId")

		// DocumentRefIDs: 100 unique allowed, 101 rejected, duplicates and blanks rejected.
		docs100 := make([]string, 100)
		for i := range docs100 {
			docs100[i] = fmt.Sprintf("doc-%03d", 99-i)
		}
		p = validSampleInsurancePolicy(InsurancePolicyAuto)
		p.DocumentRefIDs = docs100
		canon, err := p.Canonical()
		if err != nil {
			t.Fatalf("100 unique documentRefIds should pass: %v", err)
		}
		if len(canon.DocumentRefIDs) != 100 || canon.DocumentRefIDs[0] != "doc-000" || canon.DocumentRefIDs[99] != "doc-099" {
			t.Fatalf("documentRefIds not sorted ascending: first=%q last=%q", canon.DocumentRefIDs[0], canon.DocumentRefIDs[99])
		}

		p.DocumentRefIDs = append(docs100, "doc-100")
		assertInsurancePolicyInvalidPointer(t, p.Validate(), "/documentRefIds")

		p.DocumentRefIDs = []string{"doc-a", "doc-a"}
		assertInsurancePolicyInvalidPointer(t, p.Validate(), "/documentRefIds/1")

		p.DocumentRefIDs = []string{"doc-a", "  "}
		assertInsurancePolicyInvalidPointer(t, p.Validate(), "/documentRefIds/1")
	})
}

func TestInsurancePolicySecretRejectionOnPolicyNumber(t *testing.T) {
	t.Parallel()

	base58Tail50 := "123456789ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqr"
	base58Tail51 := "123456789ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrs"
	hex64 := "4c0883a69102937d6231471b5dbb6204fe5129617082792ae468d01a3f362318"
	nostrKey := "nsec1" + strings.Repeat("q", 58)
	ageKey := "AGE-SECRET-KEY-1" + strings.Repeat("Q", 58)
	bip12Short := "act add age aim air all any arm art ask bag bar"
	bip12Full := "abandon ability able about above absent absorb abstract absurd abuse access accident"

	cases := []struct {
		name        string
		input       string
		secretToken string
	}{
		{
			name:        "PEM private key header",
			input:       "-----BEGIN " + "PRIVATE KEY-----\nMIIEvQIBADANBgkqhkiG9w0\n-----END " + "PRIVATE KEY-----",
			secretToken: "MIIEvQIBADANBgkqhkiG9w0",
		},
		{
			name:        "HD xprv key",
			input:       "xprv" + base58Tail50,
			secretToken: "xprv" + base58Tail50,
		},
		{
			name:        "WIF compressed key",
			input:       "K" + base58Tail51,
			secretToken: "K" + base58Tail51,
		},
		{
			name:        "Nostr nsec1 key",
			input:       nostrKey,
			secretToken: nostrKey,
		},
		{
			name:        "age secret key",
			input:       ageKey,
			secretToken: ageKey,
		},
		{
			name:        "64-char hex key",
			input:       hex64,
			secretToken: hex64,
		},
		{
			name:        "0x-prefixed 64-char hex key",
			input:       "0x" + hex64,
			secretToken: hex64,
		},
		{
			name:        "12-word BIP-39 within 80 bytes",
			input:       bip12Short,
			secretToken: "act",
		},
		{
			name:        "12-word BIP-39 exceeding 80 bytes",
			input:       bip12Full,
			secretToken: "abandon",
		},
		{
			name:        "explicit private_key label",
			input:       "private_key=super-secret-token-xyz",
			secretToken: "super-secret-token-xyz",
		},
		{
			name:        "explicit seed phrase label",
			input:       "seed phrase: alpha beta gamma",
			secretToken: "alpha",
		},
		{
			name:        "whitespace-padded 64-char hex key exceeding scan limit before trim",
			input:       strings.Repeat(" ", insurancePolicySecretScanLimitBytes+16) + hex64,
			secretToken: hex64,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := validSampleInsurancePolicy(InsurancePolicyUmbrella)
			p.PolicyNumber = tc.input
			err := p.Validate()
			assertInsurancePolicyInvalidPointer(t, err, "/policyNumber")
			if strings.Contains(err.Error(), tc.secretToken) {
				t.Fatalf("error echoed secret token %q: %v", tc.secretToken, err)
			}

			saveReq := SaveInsurancePolicyRequest{
				Payload:     p,
				EffectiveAt: "2026-06-01",
			}
			errSave := saveReq.Validate()
			assertInsurancePolicyInvalidPointer(t, errSave, "/payload/policyNumber")
			if strings.Contains(errSave.Error(), tc.secretToken) {
				t.Fatalf("save error echoed secret token %q: %v", tc.secretToken, errSave)
			}
		})
	}
}

func TestInsurancePolicyStrictJSONAndRequestTypes(t *testing.T) {
	t.Parallel()

	basePolicyJSON := `{
		"id":"umbrella-1",
		"kind":"umbrella",
		"carrier":"Chubb Personal Risk",
		"policyNumber":"UMB-2026-88412",
		"employerSponsored":false,
		"insuredEntityId":"person-alex",
		"ownerEntityId":"trust-family",
		"coverageAmount":{"currency":"USD","amount":"2000000.00"},
		"deductible":{"currency":"USD","amount":"1000.00"},
		"annualPremium":{"currency":"USD","amount":"685.50"},
		"renewalDate":"2026-11-15"
	}`

	t.Run("unknown fields, attachments, nulls, duplicate keys, and explicit blanks rejected", func(t *testing.T) {
		var p InsurancePolicy
		if err := json.Unmarshal([]byte(basePolicyJSON), &p); err != nil {
			t.Fatalf("base policy JSON failed: %v", err)
		}
		if err := p.Validate(); err != nil {
			t.Fatalf("base policy validate failed: %v", err)
		}

		badPayloads := []struct {
			name        string
			raw         string
			wantPointer string
		}{
			{
				name:        "unknown attachments field",
				raw:         strings.Replace(basePolicyJSON, `"renewalDate":"2026-11-15"`, `"renewalDate":"2026-11-15","attachments":["base64pdf"]`, 1),
				wantPointer: "/attachments",
			},
			{
				name:        "unknown extra field",
				raw:         strings.Replace(basePolicyJSON, `"renewalDate":"2026-11-15"`, `"renewalDate":"2026-11-15","unknownField":true`, 1),
				wantPointer: "/unknownField",
			},
			{
				name:        "duplicate key",
				raw:         strings.Replace(basePolicyJSON, `"kind":"umbrella",`, `"kind":"umbrella","kind":"auto",`, 1),
				wantPointer: "/kind",
			},
			{
				name:        "null optional linkedAssetRef",
				raw:         strings.Replace(basePolicyJSON, `"renewalDate":"2026-11-15"`, `"renewalDate":"2026-11-15","linkedAssetRef":null`, 1),
				wantPointer: "/linkedAssetRef",
			},
			{
				name:        "explicit empty linkedAssetRef",
				raw:         strings.Replace(basePolicyJSON, `"renewalDate":"2026-11-15"`, `"renewalDate":"2026-11-15","linkedAssetRef":""`, 1),
				wantPointer: "/linkedAssetRef",
			},
			{
				name:        "explicit empty linkedExpenseId",
				raw:         strings.Replace(basePolicyJSON, `"renewalDate":"2026-11-15"`, `"renewalDate":"2026-11-15","linkedExpenseId":"  "`, 1),
				wantPointer: "/linkedExpenseId",
			},
			{
				name:        "explicit empty termEndDate",
				raw:         strings.Replace(basePolicyJSON, `"renewalDate":"2026-11-15"`, `"renewalDate":"2026-11-15","termEndDate":""`, 1),
				wantPointer: "/termEndDate",
			},
			{
				name:        "unknown field inside beneficiaries",
				raw:         strings.Replace(basePolicyJSON, `"renewalDate":"2026-11-15"`, `"renewalDate":"2026-11-15","beneficiaries":{"primary":[{"entityId":"person-a","bps":10000}],"extra":1}`, 1),
				wantPointer: "/beneficiaries/extra",
			},
			{
				name:        "unknown field inside beneficiary share",
				raw:         strings.Replace(basePolicyJSON, `"renewalDate":"2026-11-15"`, `"renewalDate":"2026-11-15","beneficiaries":{"primary":[{"entityId":"person-a","bps":10000,"note":"bad"}]}`, 1),
				wantPointer: "/beneficiaries/primary/0/note",
			},
		}

		for _, tc := range badPayloads {
			t.Run(tc.name, func(t *testing.T) {
				var target InsurancePolicy
				assertInsurancePolicyInvalidPointer(t, json.Unmarshal([]byte(tc.raw), &target), tc.wantPointer)
			})
		}
	})

	t.Run("SaveInsurancePolicyRequest", func(t *testing.T) {
		raw := fmt.Sprintf(`{"payload":%s,"effectiveAt":"2026-06-01","expectedRevision":"1","actorEntityId":"person-alex","sourceDocId":"doc-dec-1","proposalId":"prop-1"}`, basePolicyJSON)
		var req SaveInsurancePolicyRequest
		if err := json.Unmarshal([]byte(raw), &req); err != nil {
			t.Fatalf("SaveInsurancePolicyRequest unmarshal failed: %v", err)
		}
		canon, err := req.Canonical()
		if err != nil {
			t.Fatalf("SaveInsurancePolicyRequest canonical failed: %v", err)
		}
		if canon.ExpectedRevision != "1" || canon.ActorEntityID != "person-alex" {
			t.Fatalf("unexpected canonical request: %+v", canon)
		}

		// Unknown field and blank optional provenance rejections.
		assertInsurancePolicyInvalidPointer(t, json.Unmarshal([]byte(fmt.Sprintf(`{"payload":%s,"effectiveAt":"2026-06-01","extra":1}`, basePolicyJSON)), &req), "/extra")
		assertInsurancePolicyInvalidPointer(t, json.Unmarshal([]byte(fmt.Sprintf(`{"payload":%s,"effectiveAt":"2026-06-01","expectedRevision":""}`, basePolicyJSON)), &req), "/expectedRevision")
		assertInsurancePolicyInvalidPointer(t, json.Unmarshal([]byte(fmt.Sprintf(`{"payload":%s,"effectiveAt":"2026-06-01","actorEntityId":""}`, basePolicyJSON)), &req), "/actorEntityId")
		assertInsurancePolicyInvalidPointer(t, json.Unmarshal([]byte(fmt.Sprintf(`{"payload":%s,"effectiveAt":"2026-06-01","sourceDocId":""}`, basePolicyJSON)), &req), "/sourceDocId")
		assertInsurancePolicyInvalidPointer(t, json.Unmarshal([]byte(fmt.Sprintf(`{"payload":%s,"effectiveAt":"2026-06-01","proposalId":""}`, basePolicyJSON)), &req), "/proposalId")

		// Validation errors preserve /payload/* and provenance pointers.
		badSave := canon
		badSave.EffectiveAt = "2026-02-30"
		assertInsurancePolicyInvalidPointer(t, badSave.Validate(), "/effectiveAt")

		badSave = canon
		badSave.ExpectedRevision = "0"
		assertInsurancePolicyInvalidPointer(t, badSave.Validate(), "/expectedRevision")

		badSave = canon
		badSave.ProposalID = " prop-1 "
		assertInsurancePolicyInvalidPointer(t, badSave.Validate(), "/proposalId")
	})

	t.Run("InsurancePolicyIDRequest", func(t *testing.T) {
		var req InsurancePolicyIDRequest
		if err := json.Unmarshal([]byte(`{"id":"umbrella-1"}`), &req); err != nil {
			t.Fatalf("id request unmarshal failed: %v", err)
		}
		if err := req.Validate(); err != nil {
			t.Fatalf("id request validate failed: %v", err)
		}
		assertInsurancePolicyInvalidPointer(t, json.Unmarshal([]byte(`{}`), &req), "/id")
		assertInsurancePolicyInvalidPointer(t, json.Unmarshal([]byte(`{"id":"umbrella-1","extra":1}`), &req), "/extra")
		assertInsurancePolicyInvalidPointer(t, InsurancePolicyIDRequest{ID: "BAD_ID"}.Validate(), "/id")
	})

	t.Run("ListInsurancePoliciesRequest", func(t *testing.T) {
		var req ListInsurancePoliciesRequest
		if err := json.Unmarshal([]byte(`{}`), &req); err != nil {
			t.Fatalf("empty list request failed: %v", err)
		}
		if err := req.Validate(); err != nil || req.EmployerSponsored != nil {
			t.Fatalf("empty list request unexpected: req=%+v err=%v", req, err)
		}

		for _, sponsored := range []bool{false, true} {
			raw := fmt.Sprintf(`{"kind":"term_life","insuredEntityId":"person-alex","ownerEntityId":"trust-family","employerSponsored":%t}`, sponsored)
			var filtered ListInsurancePoliciesRequest
			if err := json.Unmarshal([]byte(raw), &filtered); err != nil {
				t.Fatalf("filtered list request (sponsored=%t) unmarshal failed: %v", sponsored, err)
			}
			if err := filtered.Validate(); err != nil {
				t.Fatalf("filtered list request (sponsored=%t) validate failed: %v", sponsored, err)
			}
			if filtered.Kind != InsurancePolicyTermLife ||
				filtered.InsuredEntityID != "person-alex" ||
				filtered.OwnerEntityID != "trust-family" ||
				filtered.EmployerSponsored == nil ||
				*filtered.EmployerSponsored != sponsored {
				t.Fatalf("filtered list mismatch: %+v", filtered)
			}
		}

		assertInsurancePolicyInvalidPointer(t, json.Unmarshal([]byte(`{"kind":""}`), &req), "/kind")
		assertInsurancePolicyInvalidPointer(t, json.Unmarshal([]byte(`{"kind":null}`), &req), "/kind")
		assertInsurancePolicyInvalidPointer(t, json.Unmarshal([]byte(`{"insuredEntityId":""}`), &req), "/insuredEntityId")
		assertInsurancePolicyInvalidPointer(t, json.Unmarshal([]byte(`{"ownerEntityId":""}`), &req), "/ownerEntityId")
		assertInsurancePolicyInvalidPointer(t, json.Unmarshal([]byte(`{"employerSponsored":null}`), &req), "/employerSponsored")
		assertInsurancePolicyInvalidPointer(t, json.Unmarshal([]byte(`{"extra":1}`), &req), "/extra")
		assertInsurancePolicyInvalidPointer(t, ListInsurancePoliciesRequest{Kind: InsurancePolicyKind("bogus")}.Validate(), "/kind")
		assertInsurancePolicyInvalidPointer(t, ListInsurancePoliciesRequest{InsuredEntityID: " bad "}.Validate(), "/insuredEntityId")
		assertInsurancePolicyInvalidPointer(t, ListInsurancePoliciesRequest{OwnerEntityID: "bad\n"}.Validate(), "/ownerEntityId")
	})

	t.Run("ArchiveInsurancePolicyRequest", func(t *testing.T) {
		var req ArchiveInsurancePolicyRequest
		raw := `{"id":"umbrella-1","effectiveAt":"2026-07-01","expectedRevision":"2","actorEntityId":"person-alex","sourceDocId":"doc-cancel-1","proposalId":"prop-2"}`
		if err := json.Unmarshal([]byte(raw), &req); err != nil {
			t.Fatalf("archive request unmarshal failed: %v", err)
		}
		if err := req.Validate(); err != nil {
			t.Fatalf("archive request validate failed: %v", err)
		}

		assertInsurancePolicyInvalidPointer(t, json.Unmarshal([]byte(`{"id":"umbrella-1","effectiveAt":"2026-07-01"}`), &req), "/expectedRevision")
		assertInsurancePolicyInvalidPointer(t, json.Unmarshal([]byte(`{"id":"umbrella-1","effectiveAt":"2026-07-01","expectedRevision":"2","sourceDocId":""}`), &req), "/sourceDocId")
		assertInsurancePolicyInvalidPointer(t, json.Unmarshal([]byte(`{"id":"umbrella-1","effectiveAt":"2026-07-01","expectedRevision":"2","extra":true}`), &req), "/extra")
		assertInsurancePolicyInvalidPointer(t, ArchiveInsurancePolicyRequest{ID: "BAD", EffectiveAt: "2026-07-01", ExpectedRevision: "2"}.Validate(), "/id")
		assertInsurancePolicyInvalidPointer(t, ArchiveInsurancePolicyRequest{ID: "umbrella-1", EffectiveAt: "2026-13-01", ExpectedRevision: "2"}.Validate(), "/effectiveAt")
		assertInsurancePolicyInvalidPointer(t, ArchiveInsurancePolicyRequest{ID: "umbrella-1", EffectiveAt: "2026-07-01", ExpectedRevision: ""}.Validate(), "/expectedRevision")
		assertInsurancePolicyInvalidPointer(t, ArchiveInsurancePolicyRequest{ID: "umbrella-1", EffectiveAt: "2026-07-01", ExpectedRevision: "0"}.Validate(), "/expectedRevision")
	})
}

func assertInsurancePolicyInvalidPointer(t *testing.T, err error, wantPointer string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected ErrInvalidInput at %q, got nil", wantPointer)
	}
	if !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput at %q, got %v", wantPointer, err)
	}
	gotPtr, ok := InputPointer(err)
	if !ok || gotPtr != wantPointer {
		t.Fatalf("got pointer %q (ok=%v), want %q (err=%v)", gotPtr, ok, wantPointer, err)
	}
}
