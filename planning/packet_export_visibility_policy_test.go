package planning_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/planning"
)

type visPolicyFailingStore struct {
	err error
}

func (f visPolicyFailingStore) View(_ context.Context, fn func(household.Reader) error) error {
	return fn(failingPacketReader{err: f.err})
}

func (f visPolicyFailingStore) Update(_ context.Context, _ func(household.Writer) error) error {
	return f.err
}

func (f visPolicyFailingStore) Close() error { return nil }

func mustUSDExportTest(t *testing.T, s string) planning.USD {
	t.Helper()
	u, err := planning.ParseUSD(s)
	if err != nil {
		t.Fatalf("ParseUSD(%q): %v", s, err)
	}
	return u
}

func seedVisibilityPolicyPacketHousehold(t *testing.T) *planning.Household {
	t.Helper()
	h, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatalf("WithStore: %v", err)
	}
	ctx := context.Background()

	// Entities: alice, bob, trust-main.
	for _, ent := range []planning.HouseholdEntity{
		{ID: "alice", Kind: planning.HouseholdEntityPerson, DisplayName: "Alice Example"},
		{ID: "bob", Kind: planning.HouseholdEntityPerson, DisplayName: "Bob Secret Beneficiary"},
		{ID: "trust-main", Kind: planning.HouseholdEntityTrust, DisplayName: "Example Family Trust"},
	} {
		if _, err := h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
			Payload:     ent,
			EffectiveAt: "2024-01-01",
		}); err != nil {
			t.Fatalf("SaveHouseholdEntity(%s): %v", ent.ID, err)
		}
	}

	// Estate instruments: revocable trust + will + medical POA.
	for _, inst := range []planning.EstateInstrument{
		{
			ID:          "inst-trust",
			Kind:        planning.EstateInstrumentRevocableTrust,
			SubjectRefs: []planning.AssetRef{"entity:trust-main"},
			Appointments: []planning.EstateAppointment{
				{Role: planning.EstateRoleTrustee, EntityRef: "entity:alice", Priority: 1},
				{Role: planning.EstateRoleSuccessorTrustee, EntityRef: "entity:bob", Priority: 2},
			},
		},
		{
			ID:          "inst-med-poa",
			Kind:        planning.EstateInstrumentMedPOA,
			SubjectRefs: []planning.AssetRef{"entity:alice"},
			Appointments: []planning.EstateAppointment{
				{Role: planning.EstateRoleAgent, EntityRef: "entity:bob", Priority: 1},
			},
		},
	} {
		if _, err := h.SaveEstateInstrument(ctx, planning.SaveEstateInstrumentRequest{
			Payload:     inst,
			EffectiveAt: "2024-01-01",
		}); err != nil {
			t.Fatalf("SaveEstateInstrument(%s): %v", inst.ID, err)
		}
	}

	// Investment accounts: acct-public and acct-secret.
	balPublic := mustUSDExportTest(t, "125000.00")
	if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID:          "acct-public",
			Name:        "Public Brokerage",
			Kind:        "brokerage",
			Institution: "Public Custodian",
			Owners:      []string{"Alice"},
			AsOf:        "2026-06-15",
			Balance:     planning.KnownBalance(balPublic),
		},
	}); err != nil {
		t.Fatalf("SaveInvestmentAccount(acct-public): %v", err)
	}
	balSecret := mustUSDExportTest(t, "987654.32")
	if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID:          "acct-secret",
			Name:        "CANARY_SECRET_ACCOUNT",
			Kind:        "brokerage",
			Institution: "Secret Custodian",
			Owners:      []string{"Bob"},
			AsOf:        "2026-06-15",
			Balance:     planning.KnownBalance(balSecret),
		},
	}); err != nil {
		t.Fatalf("SaveInvestmentAccount(acct-secret): %v", err)
	}

	// Real estate properties: home and cabin.
	for _, prop := range []planning.RealEstateProperty{
		{
			ID:                        "home",
			Name:                      "Primary Residence",
			Kind:                      "primary_residence",
			Owner:                     "Alice",
			PurchaseDate:              "2020-01-01",
			PrimaryResidenceStartDate: "2020-01-01",
			PrimaryResidenceEndDate:   "2030-01-01",
			PurchasePrice:             mustUSDExportTest(t, "500000.00"),
			ClosingCosts:              mustUSDExportTest(t, "10000.00"),
			CapitalImprovements:       mustUSDExportTest(t, "25000.00"),
		},
		{
			ID:            "cabin",
			Name:          "CANARY_HIDDEN_CABIN",
			Kind:          "rental",
			Owner:         "Bob",
			PurchaseDate:  "2021-03-01",
			InServiceDate: "2021-03-01",
			PurchasePrice: mustUSDExportTest(t, "300000.00"),
		},
	} {
		if _, err := h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{
			Property: prop,
		}); err != nil {
			t.Fatalf("SaveRealEstateProperty(%s): %v", prop.ID, err)
		}
	}

	// Lender loans: mort-home linked to home, mort-cabin linked to cabin.
	piHome := mustUSDExportTest(t, "2100.00")
	if _, err := h.SaveLenderLoan(ctx, planning.LenderLoan{
		ID:               "mort-home",
		Date:             "2020-01-01",
		Principal:        mustUSDExportTest(t, "350000.00"),
		MonthlyPI:        &piHome,
		PropertyID:       "home",
		AutopayAccountID: "checking-main",
	}); err != nil {
		t.Fatalf("SaveLenderLoan(mort-home): %v", err)
	}
	piCabin := mustUSDExportTest(t, "1200.00")
	if _, err := h.SaveLenderLoan(ctx, planning.LenderLoan{
		ID:               "mort-cabin",
		Date:             "2021-03-01",
		Principal:        mustUSDExportTest(t, "180000.00"),
		MonthlyPI:        &piCabin,
		PropertyID:       "cabin",
		AutopayAccountID: "checking-secret",
	}); err != nil {
		t.Fatalf("SaveLenderLoan(mort-cabin): %v", err)
	}

	// Saved cards and recurring property bills.
	if _, err := h.SaveCard(ctx, planning.SaveCardRequest{
		ID:                       "card-home",
		Name:                     "Primary Rewards Card",
		ClosingDay:               15,
		PaymentDay:               10,
		AutopayAccountID:         "checking-main",
		PrimaryHolderEntityRef:   "entity:alice",
		AuthorizedUserEntityRefs: []string{"entity:bob"},
	}); err != nil {
		t.Fatalf("SaveCard(card-home): %v", err)
	}
	if _, err := h.SaveCard(ctx, planning.SaveCardRequest{
		ID:                     "card-secret",
		Name:                   "CANARY_SECRET_CARD",
		ClosingDay:             20,
		PaymentDay:             12,
		AutopayAccountID:       "checking-secret",
		PrimaryHolderEntityRef: "entity:bob",
	}); err != nil {
		t.Fatalf("SaveCard(card-secret): %v", err)
	}

	autopay := true
	if _, err := h.SaveEntry(ctx, planning.Entry{
		ID:        "bill-power",
		Kind:      planning.Expense,
		Name:      "Home Electric",
		Frequency: planning.Monthly,
		StartDate: "2024-01-01",
		Category:  "utilities",
		Amount:    mustUSDExportTest(t, "140.00"),
		ObligationMeta: &planning.RecurringObligationMeta{
			LinkedPropertyID:   "home",
			Provider:           "Metro Electric",
			AccountNumberLast4: "4242",
			Autopay:            &autopay,
			PaymentMethodRef:   "card:card-home",
			PortalURL:          "https://portal.example.test/home-power",
			Notes:              "CANARY_BILL_NOTE_HOME",
		},
	}, ""); err != nil {
		t.Fatalf("SaveEntry(bill-power): %v", err)
	}
	if _, err := h.SaveEntry(ctx, planning.Entry{
		ID:        "bill-cabin",
		Kind:      planning.Expense,
		Name:      "Cabin Propane",
		Frequency: planning.Monthly,
		StartDate: "2024-01-01",
		Category:  "utilities",
		Amount:    mustUSDExportTest(t, "90.00"),
		ObligationMeta: &planning.RecurringObligationMeta{
			LinkedPropertyID:   "cabin",
			Provider:           "CANARY_CABIN_PROPANE",
			AccountNumberLast4: "9999",
			Autopay:            &autopay,
			PaymentMethodRef:   "account:checking-secret",
			PortalURL:          "https://portal.example.test/cabin-propane",
			Notes:              "CANARY_BILL_NOTE_CABIN",
		},
	}, ""); err != nil {
		t.Fatalf("SaveEntry(bill-cabin): %v", err)
	}

	// Other assets: collectible + crypto custody.
	valCoins := mustUSDExportTest(t, "18000.00")
	basisCoins := mustUSDExportTest(t, "10000.00")
	if _, err := h.SaveOtherAsset(ctx, planning.SaveOtherAssetRequest{
		Payload: planning.OtherAsset{
			ID:           "gold-coins",
			Kind:         planning.OtherAssetCollectible,
			Name:         "Gold Coins",
			ValuationUSD: &valCoins,
			ValuedAsOf:   "2026-06-01",
			CostBasisUSD: &basisCoins,
			CustodyNote:  "CANARY_CUSTODY_GOLD",
		},
		EffectiveAt: "2026-06-01",
	}); err != nil {
		t.Fatalf("SaveOtherAsset(gold-coins): %v", err)
	}
	valCrypto := mustUSDExportTest(t, "50000.00")
	basisCrypto := mustUSDExportTest(t, "20000.00")
	if _, err := h.SaveOtherAsset(ctx, planning.SaveOtherAssetRequest{
		Payload: planning.OtherAsset{
			ID:           "crypto-vault",
			Kind:         planning.OtherAssetCryptoCustody,
			Name:         "CANARY_CRYPTO_VAULT",
			ValuationUSD: &valCrypto,
			ValuedAsOf:   "2026-06-01",
			CostBasisUSD: &basisCrypto,
			CustodyNote:  "CANARY_CUSTODY_CRYPTO",
		},
		EffectiveAt: "2026-06-01",
	}); err != nil {
		t.Fatalf("SaveOtherAsset(crypto-vault): %v", err)
	}

	// Insurance policies: pol-home (linked to home) and pol-life (secret canary).
	if _, err := h.SaveInsurancePolicy(ctx, planning.SaveInsurancePolicyRequest{
		Payload: planning.InsurancePolicy{
			ID:              "pol-home",
			Kind:            planning.InsurancePolicyHome,
			Carrier:         "SafeHome Mutual",
			PolicyNumber:    "CANARY_POL_HOME_101",
			OwnerEntityID:   "alice",
			InsuredEntityID: "alice",
			LinkedAssetRef:  "property:home",
			CoverageAmount:  mustUSDExportTest(t, "600000.00"),
			Deductible:      mustUSDExportTest(t, "2500.00"),
			AnnualPremium:   mustUSDExportTest(t, "1800.00"),
			RenewalDate:     "2027-01-01",
		},
		EffectiveAt: "2025-01-01",
	}); err != nil {
		t.Fatalf("SaveInsurancePolicy(pol-home): %v", err)
	}
	if _, err := h.SaveInsurancePolicy(ctx, planning.SaveInsurancePolicyRequest{
		Payload: planning.InsurancePolicy{
			ID:                "pol-life",
			Kind:              planning.InsurancePolicyTermLife,
			Carrier:           "CANARY_LIFE_CARRIER",
			PolicyNumber:      "CANARY_POL_LIFE_202",
			EmployerSponsored: true,
			OwnerEntityID:     "alice",
			InsuredEntityID:   "alice",
			CoverageAmount:    mustUSDExportTest(t, "1000000.00"),
			Deductible:        mustUSDExportTest(t, "0.00"),
			AnnualPremium:     mustUSDExportTest(t, "1200.00"),
			RenewalDate:       "2027-01-01",
			TermEndDate:       "2036-01-01",
			Beneficiaries: &planning.PolicyBeneficiaries{
				Primary: []planning.PolicyBeneficiaryShare{
					{EntityID: "bob", Bps: 10000},
				},
			},
		},
		EffectiveAt: "2025-01-01",
	}); err != nil {
		t.Fatalf("SaveInsurancePolicy(pol-life): %v", err)
	}

	// Ownership edges: property:home (trust-funded), account:acct-public (individual), account:acct-secret (individual).
	if _, err := h.SaveOwnershipEdge(ctx, planning.SaveOwnershipEdgeRequest{
		Payload: planning.OwnershipEdge{
			AssetRef: "property:home",
			CurrentTitling: planning.OwnershipTitle{
				Kind:       planning.OwnershipTitleTrust,
				HolderRefs: []planning.AssetRef{"entity:trust-main"},
			},
			TargetTitling: planning.OwnershipTitle{
				Kind:       planning.OwnershipTitleTrust,
				HolderRefs: []planning.AssetRef{"entity:trust-main"},
			},
			FundingStatus: planning.OwnershipFundingFunded,
			Owners: []planning.OwnershipShare{
				{EntityRef: "entity:trust-main", Bps: 10000},
			},
			Beneficiaries: planning.BeneficiaryDesignations{
				Applicability: planning.BeneficiaryApplicabilityNotApplicable,
			},
			TransferEvidence: planning.TransferEvidenceNone,
			VerifiedAsOf:     "2026-01-15",
		},
		EffectiveAt: "2026-01-15",
	}); err != nil {
		t.Fatalf("SaveOwnershipEdge(property:home): %v", err)
	}
	if _, err := h.SaveOwnershipEdge(ctx, planning.SaveOwnershipEdgeRequest{
		Payload: planning.OwnershipEdge{
			AssetRef: "account:acct-public",
			CurrentTitling: planning.OwnershipTitle{
				Kind:       planning.OwnershipTitleIndividual,
				HolderRefs: []planning.AssetRef{"entity:alice"},
			},
			TargetTitling: planning.OwnershipTitle{
				Kind:       planning.OwnershipTitleTrust,
				HolderRefs: []planning.AssetRef{"entity:trust-main"},
			},
			FundingStatus: planning.OwnershipFundingPending,
			Owners: []planning.OwnershipShare{
				{EntityRef: "entity:alice", Bps: 10000},
			},
			Beneficiaries: planning.BeneficiaryDesignations{
				Applicability: planning.BeneficiaryApplicabilityDesignated,
				Primary: []planning.OwnershipShare{
					{EntityRef: "entity:bob", Bps: 10000},
				},
			},
			TransferEvidence: planning.TransferEvidencePODTOD,
			VerifiedAsOf:     "2026-02-01",
		},
		EffectiveAt: "2026-02-01",
	}); err != nil {
		t.Fatalf("SaveOwnershipEdge(account:acct-public): %v", err)
	}
	if _, err := h.SaveOwnershipEdge(ctx, planning.SaveOwnershipEdgeRequest{
		Payload: planning.OwnershipEdge{
			AssetRef: "account:acct-secret",
			CurrentTitling: planning.OwnershipTitle{
				Kind:       planning.OwnershipTitleIndividual,
				HolderRefs: []planning.AssetRef{"entity:bob"},
			},
			TargetTitling: planning.OwnershipTitle{
				Kind:       planning.OwnershipTitleIndividual,
				HolderRefs: []planning.AssetRef{"entity:bob"},
			},
			FundingStatus: planning.OwnershipFundingIntentionallyOutside,
			Owners: []planning.OwnershipShare{
				{EntityRef: "entity:bob", Bps: 10000},
			},
			Beneficiaries: planning.BeneficiaryDesignations{
				Applicability: planning.BeneficiaryApplicabilityNotApplicable,
			},
			TransferEvidence: planning.TransferEvidenceNone,
			VerifiedAsOf:     "2026-02-01",
		},
		EffectiveAt: "2026-02-01",
	}); err != nil {
		t.Fatalf("SaveOwnershipEdge(account:acct-secret): %v", err)
	}

	// Documents: deed (2026), trust (2024), med POA (2025), 1040 (2025), 1040 (2024).
	for _, doc := range []planning.DocumentRef{
		{
			ID:            "doc-deed-home",
			Kind:          planning.DocumentKindDeed,
			Title:         "Home Recorded Deed",
			URI:           "file:///vault/CANARY_URI_DEED.pdf",
			SHA256:        strings.Repeat("1", 64),
			EffectiveDate: "2026-01-15",
			VerifiedAt:    "2026-01-20T12:00:00Z",
			LinkedRefs:    []planning.AssetRef{"property:home"},
		},
		{
			ID:            "doc-trust-2024",
			Kind:          planning.DocumentKindTrust,
			Title:         "CANARY_OLD_TRUST_DOC_2024",
			URI:           "file:///vault/CANARY_URI_TRUST.pdf",
			SHA256:        strings.Repeat("2", 64),
			EffectiveDate: "2024-06-01",
			VerifiedAt:    "2024-06-02T12:00:00Z",
			LinkedRefs:    []planning.AssetRef{"entity:trust-main"},
		},
		{
			ID:            "doc-med-poa",
			Kind:          planning.DocumentKindPOA,
			POAType:       planning.POATypeMedical,
			Title:         "CANARY_MED_POA_DOC",
			URI:           "file:///vault/CANARY_URI_MED_POA.pdf",
			SHA256:        strings.Repeat("3", 64),
			EffectiveDate: "2026-02-10",
			LinkedRefs:    []planning.AssetRef{"entity:alice"},
		},
		{
			ID:            "doc-1040-2025",
			Kind:          planning.DocumentKind1040,
			TaxYear:       2025,
			Title:         "2025 Federal 1040",
			URI:           "file:///vault/CANARY_URI_1040_2025.pdf",
			SHA256:        strings.Repeat("4", 64),
			EffectiveDate: "2026-04-15",
			LinkedRefs:    []planning.AssetRef{"entity:alice"},
		},
		{
			ID:            "doc-1040-2024",
			Kind:          planning.DocumentKind1040,
			TaxYear:       2024,
			Title:         "CANARY_1040_2024_DOC",
			URI:           "file:///vault/CANARY_URI_1040_2024.pdf",
			SHA256:        strings.Repeat("5", 64),
			EffectiveDate: "2025-04-15",
			LinkedRefs:    []planning.AssetRef{"entity:alice"},
		},
	} {
		if _, err := h.SaveDocumentRef(ctx, planning.SaveDocumentRefRequest{
			Payload:     doc,
			EffectiveAt: doc.EffectiveDate,
		}); err != nil {
			t.Fatalf("SaveDocumentRef(%s): %v", doc.ID, err)
		}
	}

	// Advisor contacts: estate attorney (linked to home) and CPA (linked to acct-secret).
	for _, contact := range []planning.AdvisorContact{
		{
			ID:         "adv-estate",
			Role:       planning.AdvisorRoleEstateAttorney,
			Name:       "Morgan Counsel",
			Firm:       "Counsel LLP",
			Email:      "morgan@example.test",
			Notes:      "CANARY_ADVISOR_NOTES_ESTATE",
			LinkedRefs: []planning.AssetRef{"property:home"},
		},
		{
			ID:         "adv-cpa",
			Role:       planning.AdvisorRoleCPA,
			Name:       "CANARY_CPA_NAME",
			Firm:       "Tax LLP",
			Email:      "cpa@example.test",
			Notes:      "CANARY_ADVISOR_NOTES_CPA",
			LinkedRefs: []planning.AssetRef{"account:acct-secret"},
		},
	} {
		if _, err := h.SaveAdvisorContact(ctx, planning.SaveAdvisorContactRequest{
			Payload:     contact,
			EffectiveAt: "2025-01-01",
		}); err != nil {
			t.Fatalf("SaveAdvisorContact(%s): %v", contact.ID, err)
		}
	}

	return h
}

func TestExportAndSubPacketVisibilityPolicyRequestValidation(t *testing.T) {
	t.Run("mutual exclusivity at /visibilityPolicy for all four requests", func(t *testing.T) {
		pol := &planning.VisibilityPolicy{
			SchemaVersion: planning.VisibilityPolicySchemaVersion,
			BaseScope:     planning.ViewScopeExecutor,
		}

		checkPointer := func(name string, err error, wantPtr string) {
			t.Helper()
			if err == nil {
				t.Fatalf("%s: expected error, got nil", name)
			}
			if !errors.Is(err, planning.ErrInvalidInput) {
				t.Fatalf("%s: expected ErrInvalidInput, got %v", name, err)
			}
			ptr, ok := planning.InputPointer(err)
			if !ok || ptr != wantPtr {
				t.Fatalf("%s: pointer = (%q, %v), want (%q, true); err=%v", name, ptr, ok, wantPtr, err)
			}
		}

		checkPointer("ContinuityPacketRequest.Validate", (planning.ContinuityPacketRequest{
			AsOf:             "2026-06-15",
			ViewScope:        planning.ViewScopeExecutor,
			VisibilityPolicy: pol,
		}).Validate(), "/visibilityPolicy")

		checkPointer("OwnershipPacketRequest.Validate", (planning.OwnershipPacketRequest{
			AsOf:             "2026-06-15",
			ViewScope:        planning.ViewScopeEstateAttorney,
			VisibilityPolicy: pol,
		}).Validate(), "/visibilityPolicy")

		checkPointer("EstatePacketRequest.Validate", (planning.EstatePacketRequest{
			AsOf:             "2026-06-15",
			ViewScope:        planning.ViewScopeEstateAttorney,
			VisibilityPolicy: pol,
		}).Validate(), "/visibilityPolicy")

		checkPointer("ExportPacketRequest.Validate", (planning.ExportPacketRequest{
			Kind:             planning.PacketKindContinuity,
			AsOf:             "2026-06-15",
			ViewScope:        planning.ViewScopeExecutor,
			VisibilityPolicy: pol,
		}).Validate(), "/visibilityPolicy")

		// Also verify strict JSON decoding for all four request types.
		var cReq planning.ContinuityPacketRequest
		checkPointer("ContinuityPacketRequest JSON", json.Unmarshal([]byte(`{"asOf":"2026-06-15","viewScope":"executor","visibilityPolicy":{"schemaVersion":1,"baseScope":"executor"}}`), &cReq), "/visibilityPolicy")

		var oReq planning.OwnershipPacketRequest
		checkPointer("OwnershipPacketRequest JSON", json.Unmarshal([]byte(`{"asOf":"2026-06-15","viewScope":"estate_attorney","visibilityPolicy":{"schemaVersion":1,"baseScope":"estate_attorney"}}`), &oReq), "/visibilityPolicy")

		var eReq planning.EstatePacketRequest
		checkPointer("EstatePacketRequest JSON", json.Unmarshal([]byte(`{"asOf":"2026-06-15","viewScope":"estate_attorney","visibilityPolicy":{"schemaVersion":1,"baseScope":"estate_attorney"}}`), &eReq), "/visibilityPolicy")

		var xReq planning.ExportPacketRequest
		checkPointer("ExportPacketRequest JSON", json.Unmarshal([]byte(`{"kind":"estate","asOf":"2026-06-15","viewScope":"estate_attorney","visibilityPolicy":{"schemaVersion":1,"baseScope":"estate_attorney"}}`), &xReq), "/visibilityPolicy")

		// Null visibilityPolicy must be rejected strictly.
		checkPointer("ExportPacketRequest null visibilityPolicy", json.Unmarshal([]byte(`{"kind":"continuity","asOf":"2026-06-15","visibilityPolicy":null}`), &xReq), "/visibilityPolicy")

		// Unknown field inside visibilityPolicy preserves exact nested RFC 6901 pointer.
		checkPointer("ExportPacketRequest unknown nested policy field", json.Unmarshal([]byte(`{"kind":"continuity","asOf":"2026-06-15","visibilityPolicy":{"schemaVersion":1,"bogus":true}}`), &xReq), "/visibilityPolicy/bogus")

		// EffectiveRange violation on asOf rejected at /asOf across all four requests.
		outOfRange := &planning.VisibilityPolicy{
			SchemaVersion: planning.VisibilityPolicySchemaVersion,
			BaseScope:     planning.ViewScopeFull,
			EffectiveRange: &planning.VisibilityEffectiveRange{
				From:  "2026-07-01",
				Until: "2026-12-31",
			},
		}
		checkPointer("Continuity effectiveRange", (planning.ContinuityPacketRequest{AsOf: "2026-06-15", VisibilityPolicy: outOfRange}).Validate(), "/asOf")
		checkPointer("Ownership effectiveRange", (planning.OwnershipPacketRequest{AsOf: "2026-06-15", VisibilityPolicy: outOfRange}).Validate(), "/asOf")
		checkPointer("Estate effectiveRange", (planning.EstatePacketRequest{AsOf: "2026-06-15", VisibilityPolicy: outOfRange}).Validate(), "/asOf")
		checkPointer("Export effectiveRange", (planning.ExportPacketRequest{Kind: planning.PacketKindContinuity, AsOf: "2026-06-15", VisibilityPolicy: outOfRange}).Validate(), "/asOf")

		// ExportPacketRequest CPA taxYear outside visibilityPolicy.taxYears rejected at /taxYear.
		checkPointer("Export CPA taxYear outside taxYears", (planning.ExportPacketRequest{
			Kind:    planning.PacketKindCPA,
			AsOf:    "2026-06-15",
			TaxYear: 2025,
			VisibilityPolicy: &planning.VisibilityPolicy{
				SchemaVersion: planning.VisibilityPolicySchemaVersion,
				BaseScope:     planning.ViewScopeCPA,
				TaxYears:      []int{2024},
			},
		}).Validate(), "/taxYear")
	})

	t.Run("ExportPacketResult.Validate accepts ViewScopeCustom + 64-hex PolicyDigest and rejects invalid digest", func(t *testing.T) {
		pol := planning.VisibilityPolicy{
			SchemaVersion:   planning.VisibilityPolicySchemaVersion,
			BaseScope:       planning.ViewScopeExecutor,
			DenyFieldGroups: []planning.VisibilityFieldGroup{planning.VisibilityFieldInsurancePolicyNumber},
		}
		compiled, err := planning.CompileVisibilityPolicy(pol)
		if err != nil {
			t.Fatalf("CompileVisibilityPolicy: %v", err)
		}
		meta, err := planning.NewScopeProjectionMetaForPolicy(compiled)
		if err != nil {
			t.Fatalf("NewScopeProjectionMetaForPolicy: %v", err)
		}
		cont := &planning.ContinuityPacket{
			SchemaVersion: planning.ContinuityPacketSchemaVersion,
			AsOf:          "2026-06-15",
			ScopeMeta:     meta,
			Completeness:  planning.ContinuityPacketCompleteness{Complete: true, MissingInputs: []string{}},
			AccountsDirectory: planning.ContinuityAccountsDirectory{
				InvestmentAccounts: []planning.ContinuityInvestmentAccount{},
				DepositAccounts:    []planning.ContinuityDepositAccount{},
				Cards:              []planning.ContinuityCardAccount{},
				LenderLoans:        []planning.ContinuityLenderLoan{},
				OtherAssets:        []planning.ContinuityOtherAsset{},
			},
			Properties:        []planning.ContinuityPropertySection{},
			InsurancePolicies: []planning.ContinuityInsurancePolicy{},
			Fiduciaries:       []planning.ContinuityFiduciaryInstrument{},
			Documents:         []planning.ContinuityDocumentEntry{},
			AdvisorContacts:   []planning.ProjectedAdvisorContact{},
			HealthFlags:       []planning.GraphHealthFlag{},
		}
		if err := cont.Validate(); err != nil {
			t.Fatalf("ContinuityPacket.Validate custom: %v", err)
		}

		res := planning.ExportPacketResult{
			SchemaVersion: planning.PacketExportSchemaVersion,
			Kind:          planning.PacketKindContinuity,
			Format:        planning.PacketFormatJSON,
			AsOf:          "2026-06-15",
			EngineVersion: "test",
			ScopeMeta:     meta,
			Completeness:  planning.PacketCompleteness{Complete: true, MissingInputs: []string{}},
			Continuity:    cont,
		}
		digest, err := planning.ComputeExportPacketDigest(res)
		if err != nil {
			t.Fatalf("ComputeExportPacketDigest: %v", err)
		}
		res.PacketDigest = digest
		if err := res.Validate(); err != nil {
			t.Fatalf("ExportPacketResult.Validate custom: %v", err)
		}

		raw, err := json.Marshal(res)
		if err != nil {
			t.Fatalf("json.Marshal: %v", err)
		}
		var roundTrip planning.ExportPacketResult
		if err := json.Unmarshal(raw, &roundTrip); err != nil {
			t.Fatalf("json.Unmarshal custom ExportPacketResult: %v", err)
		}
		if roundTrip.ScopeMeta.ViewScope != planning.ViewScopeCustom || roundTrip.ScopeMeta.PolicyDigest != compiled.Digest() {
			t.Fatalf("roundTrip ScopeMeta = %+v, want custom + %s", roundTrip.ScopeMeta, compiled.Digest())
		}

		// Invalid PolicyDigest on ViewScopeCustom must fail at /scopeMeta/policyDigest.
		badRes := res
		badRes.ScopeMeta.PolicyDigest = "not-a-sha256"
		err = badRes.Validate()
		if !errors.Is(err, planning.ErrInvalidInput) {
			t.Fatalf("expected ErrInvalidInput for bad custom policyDigest, got %v", err)
		}
		if ptr, ok := planning.InputPointer(err); !ok || ptr != "/scopeMeta/policyDigest" {
			t.Fatalf("pointer = (%q, %v), want /scopeMeta/policyDigest", ptr, ok)
		}
	})
}

func TestContinuityPacketVisibilityPolicyProjection(t *testing.T) {
	ctx := context.Background()
	h := seedVisibilityPolicyPacketHousehold(t)
	asOf := "2026-06-15"

	t.Run("allowAssetRefs + taxYears + effectiveRange + field-group overrides", func(t *testing.T) {
		pol := &planning.VisibilityPolicy{
			SchemaVersion: planning.VisibilityPolicySchemaVersion,
			BaseScope:     planning.ViewScopeExecutor,
			AllowAssetRefs: []planning.AssetRef{
				"entity:alice",
				"property:home",
				"account:acct-public",
				"account:checking-main",
				"policy:pol-home",
				"other:gold-coins",
			},
			AllowFieldGroups: []planning.VisibilityFieldGroup{
				planning.VisibilityFieldDocumentURI,
				planning.VisibilityFieldObligationNotes,
			},
			DenyFieldGroups: []planning.VisibilityFieldGroup{
				planning.VisibilityFieldInsurancePolicyNumber,
				planning.VisibilityFieldOtherAssetCustodyNote,
				planning.VisibilityFieldLoanFinancials,
			},
			TaxYears: []int{2025},
			EffectiveRange: &planning.VisibilityEffectiveRange{
				From:  "2026-01-01",
				Until: "2026-12-31",
			},
		}
		compiled, err := planning.CompileVisibilityPolicy(*pol)
		if err != nil {
			t.Fatalf("CompileVisibilityPolicy: %v", err)
		}

		pkt, err := h.BuildContinuityPacket(ctx, planning.ContinuityPacketRequest{
			AsOf:             asOf,
			VisibilityPolicy: pol,
			RealEstateMarketValues: map[string]planning.USD{
				"home": mustUSDExportTest(t, "650000.00"),
			},
		})
		if err != nil {
			t.Fatalf("BuildContinuityPacket: %v", err)
		}
		if err := pkt.Validate(); err != nil {
			t.Fatalf("pkt.Validate: %v", err)
		}
		if pkt.ScopeMeta.ViewScope != planning.ViewScopeCustom {
			t.Fatalf("ViewScope = %q, want custom", pkt.ScopeMeta.ViewScope)
		}
		if pkt.ScopeMeta.PolicyDigest != compiled.Digest() {
			t.Fatalf("PolicyDigest = %q, want %q", pkt.ScopeMeta.PolicyDigest, compiled.Digest())
		}

		rawBytes, err := json.Marshal(pkt)
		if err != nil {
			t.Fatalf("json.Marshal: %v", err)
		}
		raw := string(rawBytes)

		// Denied / out-of-allowlist / out-of-range / out-of-taxYear records must never appear.
		for _, forbidden := range []string{
			"acct-secret",
			"CANARY_SECRET_ACCOUNT",
			"CANARY_HIDDEN_CABIN",
			"mort-cabin",
			"checking-secret",
			"CANARY_SECRET_CARD",
			"CANARY_CABIN_PROPANE",
			"CANARY_BILL_NOTE_CABIN",
			"CANARY_CRYPTO_VAULT",
			"CANARY_CUSTODY_GOLD",
			"CANARY_CUSTODY_CRYPTO",
			"CANARY_LIFE_CARRIER",
			"CANARY_POL_HOME_101",
			"CANARY_POL_LIFE_202",
			"CANARY_OLD_TRUST_DOC_2024",
			"CANARY_1040_2024_DOC",
			"CANARY_CPA_NAME",
			"CANARY_ADVISOR_NOTES_ESTATE",
			"Bob Secret Beneficiary",
			"entity:bob",
		} {
			if strings.Contains(raw, forbidden) {
				t.Errorf("custom ContinuityPacket leaked forbidden token %q", forbidden)
			}
		}

		// Allowed items and policy-enabled field groups must be present.
		for _, required := range []string{
			"acct-public",
			"Primary Residence",
			"mort-home",
			"Home Recorded Deed",
			"file:///vault/CANARY_URI_DEED.pdf",
			"2025 Federal 1040",
			"CANARY_BILL_NOTE_HOME",
			"SafeHome Mutual",
			"Gold Coins",
			"Morgan Counsel",
		} {
			if !strings.Contains(raw, required) {
				t.Errorf("custom ContinuityPacket missing expected token %q", required)
			}
		}

		// Loan financial balances must be omitted because loan_financials was denied.
		if len(pkt.AccountsDirectory.LenderLoans) != 1 {
			t.Fatalf("LenderLoans len = %d, want 1", len(pkt.AccountsDirectory.LenderLoans))
		}
		if pkt.AccountsDirectory.LenderLoans[0].RemainingDebtUSD != nil || pkt.AccountsDirectory.LenderLoans[0].MonthlyPIUSD != nil {
			t.Errorf("expected loan balances omitted when loan_financials denied, got %+v", pkt.AccountsDirectory.LenderLoans[0])
		}
	})

	t.Run("denyAssetRefs omits denied records without leaking raw IDs into PolicyOmittedDomains", func(t *testing.T) {
		pol := &planning.VisibilityPolicy{
			SchemaVersion: planning.VisibilityPolicySchemaVersion,
			BaseScope:     planning.ViewScopeFull,
			DenyAssetRefs: []planning.AssetRef{
				"account:acct-secret",
				"property:cabin",
				"policy:pol-life",
				"doc:doc-med-poa",
				"other:crypto-vault",
			},
		}
		pkt, err := h.BuildContinuityPacket(ctx, planning.ContinuityPacketRequest{
			AsOf:             asOf,
			VisibilityPolicy: pol,
		})
		if err != nil {
			t.Fatalf("BuildContinuityPacket: %v", err)
		}
		for _, tok := range pkt.ScopeMeta.PolicyOmittedDomains {
			if strings.Contains(tok, "acct-secret") || strings.Contains(tok, "cabin") || strings.Contains(tok, "pol-life") || strings.Contains(tok, "doc-med-poa") {
				t.Errorf("PolicyOmittedDomains leaked raw denied ref: %q", tok)
			}
		}
		rawBytes, _ := json.Marshal(pkt)
		raw := string(rawBytes)
		for _, forbidden := range []string{
			"acct-secret",
			"CANARY_SECRET_ACCOUNT",
			"CANARY_HIDDEN_CABIN",
			"CANARY_LIFE_CARRIER",
			"CANARY_MED_POA_DOC",
			"CANARY_CRYPTO_VAULT",
		} {
			if strings.Contains(raw, forbidden) {
				t.Errorf("denyAssetRefs ContinuityPacket leaked %q", forbidden)
			}
		}
	})

	t.Run("denyAssetRefs omits denied entity from insurance policies and clears autopay status for denied payment accounts", func(t *testing.T) {
		pol := &planning.VisibilityPolicy{
			SchemaVersion: planning.VisibilityPolicySchemaVersion,
			BaseScope:     planning.ViewScopeFull,
			DenyAssetRefs: []planning.AssetRef{
				"entity:alice",
				"account:checking-main",
			},
		}
		cPkt, err := h.BuildContinuityPacket(ctx, planning.ContinuityPacketRequest{
			AsOf:             asOf,
			VisibilityPolicy: pol,
		})
		if err != nil {
			t.Fatalf("BuildContinuityPacket(deny entity+account): %v", err)
		}
		for _, p := range cPkt.InsurancePolicies {
			if p.InsuredEntityID == "alice" || p.OwnerEntityID == "alice" || p.InsuredEntityName != "" || p.OwnerEntityName != "" {
				t.Errorf("ContinuityPacket policy %s leaked denied entity alice: %+v", p.ID, p)
			}
		}
		for _, loan := range cPkt.AccountsDirectory.LenderLoans {
			if loan.ID == "mort-home" && (loan.AutopayAccountID != "" || loan.AutopayAccountStatus != "") {
				t.Errorf("ContinuityPacket loan mort-home leaked denied autopay account or status: %+v", loan)
			}
		}
		for _, card := range cPkt.AccountsDirectory.Cards {
			if card.ID == "card-home" && (card.AutopayAccountID != "" || card.AutopayAccountStatus != "") {
				t.Errorf("ContinuityPacket card card-home leaked denied autopay account or status: %+v", card)
			}
		}
		for _, prop := range cPkt.Properties {
			if prop.Property.ID == "home" {
				for _, m := range prop.Mortgages {
					if m.LoanID == "mort-home" && (m.AutopayAccountID != "" || m.AutopayAccountStatus != "") {
						t.Errorf("ContinuityPacket property mortgage mort-home leaked denied autopay account or status: %+v", m)
					}
				}
			}
		}

		ePkt, err := h.BuildEstatePacket(ctx, planning.EstatePacketRequest{
			AsOf:             asOf,
			VisibilityPolicy: pol,
		})
		if err != nil {
			t.Fatalf("BuildEstatePacket(deny entity): %v", err)
		}
		if len(ePkt.InsurancePolicies) != 0 {
			t.Errorf("EstatePacket expected insurance policies referencing denied entity alice to fail closed, got %+v", ePkt.InsurancePolicies)
		}
		if raw, err := json.Marshal(ePkt); err != nil {
			t.Fatalf("json.Marshal(ePkt): %v", err)
		} else if strings.Contains(string(raw), "entity:alice") {
			t.Errorf("EstatePacket JSON leaked denied entity:alice")
		}
	})

	t.Run("SanitizeErrorForPolicy masks storage errors for custom policy", func(t *testing.T) {
		failH, err := planning.WithStore(visPolicyFailingStore{err: errors.New("raw sqlite key account:CANARY_SECRET_999 corrupt")})
		if err != nil {
			t.Fatalf("WithStore: %v", err)
		}
		_, err = failH.BuildContinuityPacket(ctx, planning.ContinuityPacketRequest{
			AsOf: asOf,
			VisibilityPolicy: &planning.VisibilityPolicy{
				SchemaVersion:   planning.VisibilityPolicySchemaVersion,
				BaseScope:       planning.ViewScopeFull,
				DenyFieldGroups: []planning.VisibilityFieldGroup{planning.VisibilityFieldDocumentURI},
			},
		})
		if err == nil {
			t.Fatal("expected error from failing store")
		}
		if strings.Contains(err.Error(), "CANARY_SECRET_999") {
			t.Fatalf("custom ContinuityPacket error leaked raw storage text: %v", err)
		}
	})
}

func TestOwnershipAndEstatePacketVisibilityPolicyProjection(t *testing.T) {
	ctx := context.Background()
	h := seedVisibilityPolicyPacketHousehold(t)
	asOf := "2026-06-15"

	t.Run("OwnershipPacket enforces denyFieldGroups ownership_non_tax_title and denyAssetRefs in JSON and SVG", func(t *testing.T) {
		pol := &planning.VisibilityPolicy{
			SchemaVersion: planning.VisibilityPolicySchemaVersion,
			BaseScope:     planning.ViewScopeEstateAttorney,
			DenyFieldGroups: []planning.VisibilityFieldGroup{
				planning.VisibilityFieldOwnershipNonTaxTitle,
			},
			DenyAssetRefs: []planning.AssetRef{
				"account:acct-secret",
				"entity:bob",
				"property:cabin",
			},
		}
		compiled, err := planning.CompileVisibilityPolicy(*pol)
		if err != nil {
			t.Fatalf("CompileVisibilityPolicy: %v", err)
		}

		pkt, err := h.BuildOwnershipPacket(ctx, planning.OwnershipPacketRequest{
			AsOf:             asOf,
			VisibilityPolicy: pol,
		})
		if err != nil {
			t.Fatalf("BuildOwnershipPacket: %v", err)
		}
		if pkt.ScopeMeta.ViewScope != planning.ViewScopeCustom || pkt.ScopeMeta.PolicyDigest != compiled.Digest() {
			t.Fatalf("ScopeMeta = %+v, want custom + %s", pkt.ScopeMeta, compiled.Digest())
		}
		if err := pkt.Graph.Validate(); err != nil {
			t.Fatalf("pkt.Graph.Validate: %v", err)
		}
		if !strings.HasPrefix(strings.TrimSpace(pkt.SVG), "<svg ") {
			t.Fatalf("expected valid SVG payload, got prefix %q", pkt.SVG[:min(32, len(pkt.SVG))])
		}

		// With ownership_non_tax_title denied, non-trust brokerage account:acct-public is excluded from AssetTitling,
		// while property:home (real property + revocable trust) remains visible.
		if len(pkt.AssetTitling) != 1 || pkt.AssetTitling[0].AssetRef != "property:home" {
			t.Fatalf("AssetTitling = %+v, want only [property:home]", pkt.AssetTitling)
		}

		rawBytes, _ := json.Marshal(pkt)
		raw := string(rawBytes)
		for _, forbidden := range []string{
			"acct-secret",
			"CANARY_SECRET_ACCOUNT",
			"CANARY_HIDDEN_CABIN",
			"Bob Secret Beneficiary",
			"entity:bob",
		} {
			if strings.Contains(raw, forbidden) {
				t.Errorf("OwnershipPacket JSON leaked %q", forbidden)
			}
			if strings.Contains(pkt.SVG, forbidden) {
				t.Errorf("OwnershipPacket SVG leaked %q", forbidden)
			}
		}
	})

	t.Run("EstatePacket enforces allowAssetRefs, effectiveRange, and selective field grants", func(t *testing.T) {
		pol := &planning.VisibilityPolicy{
			SchemaVersion: planning.VisibilityPolicySchemaVersion,
			BaseScope:     planning.ViewScopeEstateAttorney,
			AllowAssetRefs: []planning.AssetRef{
				"entity:alice",
				"entity:trust-main",
				"property:home",
				"policy:pol-home",
			},
			AllowFieldGroups: []planning.VisibilityFieldGroup{
				planning.VisibilityFieldDocumentURI,
				planning.VisibilityFieldInsurancePolicyNumber,
				planning.VisibilityFieldAdvisorNotes,
			},
			EffectiveRange: &planning.VisibilityEffectiveRange{
				From:  "2026-01-01",
				Until: "2026-12-31",
			},
		}
		compiled, err := planning.CompileVisibilityPolicy(*pol)
		if err != nil {
			t.Fatalf("CompileVisibilityPolicy: %v", err)
		}

		pkt, err := h.BuildEstatePacket(ctx, planning.EstatePacketRequest{
			AsOf:             asOf,
			VisibilityPolicy: pol,
			RealEstateMarketValues: map[string]planning.USD{
				"home": mustUSDExportTest(t, "650000.00"),
			},
		})
		if err != nil {
			t.Fatalf("BuildEstatePacket: %v", err)
		}
		if pkt.ScopeMeta.ViewScope != planning.ViewScopeCustom || pkt.ScopeMeta.PolicyDigest != compiled.Digest() {
			t.Fatalf("ScopeMeta = %+v, want custom + %s", pkt.ScopeMeta, compiled.Digest())
		}
		if len(pkt.PropertyDeeds) != 1 || pkt.PropertyDeeds[0].PropertyID != "home" {
			t.Fatalf("PropertyDeeds = %+v, want only home", pkt.PropertyDeeds)
		}
		if len(pkt.InsurancePolicies) != 1 || pkt.InsurancePolicies[0].PolicyNumber != "CANARY_POL_HOME_101" {
			t.Fatalf("InsurancePolicies = %+v, want pol-home with policy-permitted policyNumber", pkt.InsurancePolicies)
		}
		if len(pkt.AdvisorContacts) != 1 || pkt.AdvisorContacts[0].Notes != "CANARY_ADVISOR_NOTES_ESTATE" {
			t.Fatalf("AdvisorContacts = %+v, want Morgan Counsel with policy-permitted notes", pkt.AdvisorContacts)
		}

		// Home deed (effective 2026-01-15) must appear with URI; 2024 trust doc must be excluded by effectiveRange.
		foundDeed := false
		for _, doc := range pkt.DocumentChecklist {
			if doc.Document.ID == "doc-deed-home" {
				foundDeed = true
				if doc.Document.URI != "file:///vault/CANARY_URI_DEED.pdf" {
					t.Errorf("deed URI = %q, want policy-permitted URI", doc.Document.URI)
				}
			}
			if doc.Document.ID == "doc-trust-2024" {
				t.Errorf("doc-trust-2024 should have been excluded by effectiveRange")
			}
		}
		if !foundDeed {
			t.Errorf("expected doc-deed-home in DocumentChecklist")
		}

		rawBytes, _ := json.Marshal(pkt)
		raw := string(rawBytes)
		for _, forbidden := range []string{
			"CANARY_HIDDEN_CABIN",
			"acct-secret",
			"CANARY_LIFE_CARRIER",
			"CANARY_OLD_TRUST_DOC_2024",
			"Bob Secret Beneficiary",
		} {
			if strings.Contains(raw, forbidden) {
				t.Errorf("EstatePacket JSON leaked %q", forbidden)
			}
			if strings.Contains(pkt.SVG, forbidden) {
				t.Errorf("EstatePacket SVG leaked %q", forbidden)
			}
		}
	})

	t.Run("SanitizeErrorForPolicy masks storage errors for Ownership and Estate custom policies", func(t *testing.T) {
		failH, err := planning.WithStore(visPolicyFailingStore{err: errors.New("raw storage leak CANARY_ESTATE_ERR_777")})
		if err != nil {
			t.Fatalf("WithStore: %v", err)
		}
		customPol := &planning.VisibilityPolicy{
			SchemaVersion:   planning.VisibilityPolicySchemaVersion,
			BaseScope:       planning.ViewScopeFull,
			DenyFieldGroups: []planning.VisibilityFieldGroup{planning.VisibilityFieldAdvisorNotes},
		}
		if _, err := failH.BuildOwnershipPacket(ctx, planning.OwnershipPacketRequest{AsOf: asOf, VisibilityPolicy: customPol}); err == nil || strings.Contains(err.Error(), "CANARY_ESTATE_ERR_777") {
			t.Fatalf("BuildOwnershipPacket custom error sanitization failed: %v", err)
		}
		if _, err := failH.BuildEstatePacket(ctx, planning.EstatePacketRequest{AsOf: asOf, VisibilityPolicy: customPol}); err == nil || strings.Contains(err.Error(), "CANARY_ESTATE_ERR_777") {
			t.Fatalf("BuildEstatePacket custom error sanitization failed: %v", err)
		}
	})
}

func TestExportPacketAllFiveKindsVisibilityPolicyAndSixPresetParity(t *testing.T) {
	ctx := context.Background()
	h := seedVisibilityPolicyPacketHousehold(t)
	asOf := "2026-06-15"

	t.Run("custom VisibilityPolicy across all 5 packet kinds and all supported formats", func(t *testing.T) {
		customPol := &planning.VisibilityPolicy{
			SchemaVersion: planning.VisibilityPolicySchemaVersion,
			BaseScope:     planning.ViewScopeFull,
			DenyAssetRefs: []planning.AssetRef{
				"account:acct-secret",
				"property:cabin",
				"policy:pol-life",
			},
			DenyFieldGroups: []planning.VisibilityFieldGroup{
				planning.VisibilityFieldDocumentURI,
				planning.VisibilityFieldAdvisorNotes,
			},
			TaxYears: []int{2025, 2026},
		}
		compiled, err := planning.CompileVisibilityPolicy(*customPol)
		if err != nil {
			t.Fatalf("CompileVisibilityPolicy: %v", err)
		}

		for _, kind := range planning.AllPacketKinds() {
			formats := []planning.PacketFormat{planning.PacketFormatJSON, planning.PacketFormatHTML}
			if kind.SupportsSVG() {
				formats = append(formats, planning.PacketFormatSVG)
			}
			for _, format := range formats {
				req := planning.ExportPacketRequest{
					Kind:             kind,
					AsOf:             asOf,
					Format:           format,
					VisibilityPolicy: customPol,
				}
				if kind == planning.PacketKindCPA {
					req.TaxYear = 2026
				}
				res, err := h.ExportPacket(ctx, req)
				if err != nil {
					t.Fatalf("ExportPacket(%s, %s): %v", kind, format, err)
				}
				if err := res.Validate(); err != nil {
					t.Fatalf("ExportPacketResult.Validate(%s, %s): %v", kind, format, err)
				}
				if res.ScopeMeta.ViewScope != planning.ViewScopeCustom {
					t.Errorf("%s/%s: ScopeMeta.ViewScope = %q, want custom", kind, format, res.ScopeMeta.ViewScope)
				}
				if res.ScopeMeta.PolicyDigest != compiled.Digest() {
					t.Errorf("%s/%s: PolicyDigest = %q, want %q", kind, format, res.ScopeMeta.PolicyDigest, compiled.Digest())
				}
				raw, err := json.Marshal(res)
				if err != nil {
					t.Fatalf("Marshal(%s, %s): %v", kind, format, err)
				}
				var decoded planning.ExportPacketResult
				if err := json.Unmarshal(raw, &decoded); err != nil {
					t.Fatalf("Unmarshal(%s, %s): %v", kind, format, err)
				}
				for _, forbidden := range []string{
					"CANARY_SECRET_ACCOUNT",
					"CANARY_HIDDEN_CABIN",
					"CANARY_LIFE_CARRIER",
					"CANARY_URI_DEED",
					"CANARY_ADVISOR_NOTES_ESTATE",
				} {
					if strings.Contains(string(raw), forbidden) {
						t.Errorf("%s/%s leaked %q", kind, format, forbidden)
					}
				}
				if format == planning.PacketFormatSVG && !strings.HasPrefix(strings.TrimSpace(res.SVG), "<svg ") {
					t.Errorf("%s/svg: missing <svg> payload", kind)
				}
			}
		}
	})

	t.Run("6-preset bit-for-bit parity between ViewScope and VisibilityPolicy baseScope", func(t *testing.T) {
		for _, scope := range planning.AllViewScopes() {
			pol := &planning.VisibilityPolicy{
				SchemaVersion: planning.VisibilityPolicySchemaVersion,
				BaseScope:     scope,
			}

			// Standalone ContinuityPacket parity.
			cScope, err := h.BuildContinuityPacket(ctx, planning.ContinuityPacketRequest{AsOf: asOf, ViewScope: scope})
			if err != nil {
				t.Fatalf("BuildContinuityPacket(%s): %v", scope, err)
			}
			cPolicy, err := h.BuildContinuityPacket(ctx, planning.ContinuityPacketRequest{AsOf: asOf, VisibilityPolicy: pol})
			if err != nil {
				t.Fatalf("BuildContinuityPacket(policy %s): %v", scope, err)
			}
			cScopeJSON, _ := json.Marshal(cScope)
			cPolicyJSON, _ := json.Marshal(cPolicy)
			if !bytes.Equal(cScopeJSON, cPolicyJSON) {
				t.Errorf("ContinuityPacket preset %s JSON mismatch between ViewScope and VisibilityPolicy", scope)
			}

			// Standalone OwnershipPacket parity.
			oScope, err := h.BuildOwnershipPacket(ctx, planning.OwnershipPacketRequest{AsOf: asOf, ViewScope: scope})
			if err != nil {
				t.Fatalf("BuildOwnershipPacket(%s): %v", scope, err)
			}
			oPolicy, err := h.BuildOwnershipPacket(ctx, planning.OwnershipPacketRequest{AsOf: asOf, VisibilityPolicy: pol})
			if err != nil {
				t.Fatalf("BuildOwnershipPacket(policy %s): %v", scope, err)
			}
			oScopeJSON, _ := json.Marshal(oScope)
			oPolicyJSON, _ := json.Marshal(oPolicy)
			if !bytes.Equal(oScopeJSON, oPolicyJSON) {
				t.Errorf("OwnershipPacket preset %s JSON mismatch between ViewScope and VisibilityPolicy", scope)
			}
			if oScope.SVG != oPolicy.SVG {
				t.Errorf("OwnershipPacket preset %s SVG mismatch", scope)
			}

			// Standalone EstatePacket parity.
			eScope, err := h.BuildEstatePacket(ctx, planning.EstatePacketRequest{AsOf: asOf, ViewScope: scope})
			if err != nil {
				t.Fatalf("BuildEstatePacket(%s): %v", scope, err)
			}
			ePolicy, err := h.BuildEstatePacket(ctx, planning.EstatePacketRequest{AsOf: asOf, VisibilityPolicy: pol})
			if err != nil {
				t.Fatalf("BuildEstatePacket(policy %s): %v", scope, err)
			}
			eScopeJSON, _ := json.Marshal(eScope)
			ePolicyJSON, _ := json.Marshal(ePolicy)
			if !bytes.Equal(eScopeJSON, ePolicyJSON) {
				t.Errorf("EstatePacket preset %s JSON mismatch between ViewScope and VisibilityPolicy", scope)
			}
			if eScope.SVG != ePolicy.SVG {
				t.Errorf("EstatePacket preset %s SVG mismatch", scope)
			}

			// Unified ExportPacket parity across all 5 kinds and supported formats.
			for _, kind := range planning.AllPacketKinds() {
				formats := []planning.PacketFormat{planning.PacketFormatJSON}
				if kind.SupportsSVG() {
					formats = append(formats, planning.PacketFormatSVG)
				}
				for _, format := range formats {
					reqScope := planning.ExportPacketRequest{
						Kind:      kind,
						AsOf:      asOf,
						Format:    format,
						ViewScope: scope,
					}
					reqPolicy := planning.ExportPacketRequest{
						Kind:             kind,
						AsOf:             asOf,
						Format:           format,
						VisibilityPolicy: pol,
					}
					if kind == planning.PacketKindCPA {
						reqScope.TaxYear = 2026
						reqPolicy.TaxYear = 2026
					}
					resScope, err := h.ExportPacket(ctx, reqScope)
					if err != nil {
						t.Fatalf("ExportPacket(%s, %s, %s): %v", kind, format, scope, err)
					}
					resPolicy, err := h.ExportPacket(ctx, reqPolicy)
					if err != nil {
						t.Fatalf("ExportPacket(%s, %s, policy %s): %v", kind, format, scope, err)
					}
					if resScope.PacketDigest != resPolicy.PacketDigest {
						t.Errorf("ExportPacket(%s, %s, %s) PacketDigest mismatch: %s vs %s", kind, format, scope, resScope.PacketDigest, resPolicy.PacketDigest)
					}
					if resPolicy.ScopeMeta.ViewScope != scope || resPolicy.ScopeMeta.PolicyDigest != "" {
						t.Errorf("ExportPacket(%s, %s, %s) ScopeMeta = %+v, want preset %q with empty policyDigest", kind, format, scope, resPolicy.ScopeMeta, scope)
					}
					b1, _ := json.Marshal(resScope)
					b2, _ := json.Marshal(resPolicy)
					if !bytes.Equal(b1, b2) {
						t.Errorf("ExportPacket(%s, %s, %s) JSON not bit-for-bit identical", kind, format, scope)
					}
				}
			}
		}
	})
}
