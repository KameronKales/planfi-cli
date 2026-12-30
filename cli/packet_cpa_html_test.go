package cli

import (
	"context"
	"html"
	"regexp"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/planning"
)

var (
	cpaHTMLAttrEventRe = regexp.MustCompile(`(?i)<[^>]*\bon[a-z]+\s*=`)
	cpaHTMLAttrSrcRe   = regexp.MustCompile(`(?i)<[^>]*\bsrc\s*=`)
	cpaHTMLAttrHrefRe  = regexp.MustCompile(`(?i)<[^>]*\bhref\s*=`)
)

func cliCPAUSD(t *testing.T, raw string) planning.USD {
	t.Helper()
	u, err := planning.ParseUSD(raw)
	if err != nil {
		t.Fatalf("ParseUSD(%q): %v", raw, err)
	}
	return u
}

func cliCPAUSDPtr(t *testing.T, raw string) *planning.USD {
	t.Helper()
	u := cliCPAUSD(t, raw)
	return &u
}

func seedCLICPAWorkedCase1(t *testing.T, h *planning.Household) {
	t.Helper()
	ctx := context.Background()

	lotVTI := &planning.BrokerageLot{ID: "lot-vti", Acquired: "2025-01-10", AcquisitionType: planning.BrokeragePurchase, Shares: 100}
	lotVTI.SetQuantity(planning.WholeShares(100))

	acct, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID:          "acct-taxable",
			Name:        "Joint Taxable Brokerage",
			Owners:      []string{"Alice", "Bob"},
			Institution: "Vanguard",
			Kind:        "brokerage",
			AsOf:        "2026-01-01",
			Balance:     planning.KnownBalance(cliCPAUSD(t, "30000.00")),
			Holdings: []planning.InvestmentHolding{
				{Name: "Cash", AssetClass: "cash", Value: cliCPAUSD(t, "5000.00")},
				{Name: "VTI", Symbol: "VTI", AssetClass: "us_equity", Value: cliCPAUSD(t, "25000.00"), CostBasis: cliCPAUSDPtr(t, "25000.00"), Lot: lotVTI},
			},
		},
	})
	if err != nil {
		t.Fatalf("SaveInvestmentAccount(acct-taxable): %v", err)
	}

	buyVXUS := planning.BrokerageTrade{
		ID:     "lot-vxus",
		Date:   "2026-02-01",
		Side:   "buy",
		Symbol: "VXUS",
		Price:  cliCPAUSD(t, "62.00"),
	}
	buyVXUS.SetQuantity(planning.WholeShares(50))
	acct, err = h.PostBrokerageTrade(ctx, planning.PostBrokerageTradeRequest{
		Account:  acct.Account.ID,
		Revision: acct.Revision,
		Trade:    buyVXUS,
	})
	if err != nil {
		t.Fatalf("PostBrokerageTrade(lot-vxus): %v", err)
	}

	lotBND := &planning.BrokerageLot{ID: "lot-bnd", Acquired: "2026-03-01", AcquisitionType: planning.BrokerageInherited, Shares: 100}
	lotBND.SetQuantity(planning.WholeShares(100))
	inhAcct, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID:          "acct-inherited",
			Name:        "Inherited Brokerage",
			Owners:      []string{"Alice"},
			Institution: "Fidelity",
			Kind:        "brokerage",
			AsOf:        "2026-03-01",
			Balance:     planning.KnownBalance(cliCPAUSD(t, "10000.00")),
			Holdings: []planning.InvestmentHolding{
				{Name: "Cash", AssetClass: "cash", Value: cliCPAUSD(t, "0.00")},
				{Name: "BND", Symbol: "BND", AssetClass: "us_equity", Value: cliCPAUSD(t, "10000.00"), CostBasis: cliCPAUSDPtr(t, "10000.00"), Lot: lotBND},
			},
		},
	})
	if err != nil {
		t.Fatalf("SaveInvestmentAccount(acct-inherited): %v", err)
	}

	acct, err = h.PostBrokerageDividend(ctx, planning.PostBrokerageDividendRequest{
		Account:  acct.Account.ID,
		Revision: acct.Revision,
		Dividend: planning.BrokerageDividend{
			ID:           "div-qual",
			Date:         "2026-03-20",
			Symbol:       "VTI",
			Amount:       cliCPAUSD(t, "412.55"),
			TaxCharacter: "qualified",
		},
	})
	if err != nil {
		t.Fatalf("PostBrokerageDividend(qual): %v", err)
	}
	acct, err = h.PostBrokerageDividend(ctx, planning.PostBrokerageDividendRequest{
		Account:  acct.Account.ID,
		Revision: acct.Revision,
		Dividend: planning.BrokerageDividend{
			ID:           "div-ord",
			Date:         "2026-03-20",
			Symbol:       "VXUS",
			Amount:       cliCPAUSD(t, "87.45"),
			TaxCharacter: "ordinary",
		},
	})
	if err != nil {
		t.Fatalf("PostBrokerageDividend(ord): %v", err)
	}

	sellVTI := planning.BrokerageTrade{
		ID:         "sell-vti",
		Date:       "2026-06-15",
		Side:       "sell",
		Symbol:     "VTI",
		LotID:      "lot-vti",
		Price:      cliCPAUSD(t, "280.00"),
		Commission: cliCPAUSD(t, "10.00"),
	}
	sellVTI.SetQuantity(planning.WholeShares(100))
	acct, err = h.PostBrokerageTrade(ctx, planning.PostBrokerageTradeRequest{
		Account:  acct.Account.ID,
		Revision: acct.Revision,
		Trade:    sellVTI,
	})
	if err != nil {
		t.Fatalf("PostBrokerageTrade(sell-vti): %v", err)
	}

	sellVXUS := planning.BrokerageTrade{
		ID:     "sell-vxus",
		Date:   "2026-06-15",
		Side:   "sell",
		Symbol: "VXUS",
		LotID:  "lot-vxus",
		Price:  cliCPAUSD(t, "58.00"),
	}
	sellVXUS.SetQuantity(planning.WholeShares(50))
	if _, err := h.PostBrokerageTrade(ctx, planning.PostBrokerageTradeRequest{
		Account:  acct.Account.ID,
		Revision: acct.Revision,
		Trade:    sellVXUS,
	}); err != nil {
		t.Fatalf("PostBrokerageTrade(sell-vxus): %v", err)
	}

	sellBND := planning.BrokerageTrade{
		ID:     "sell-bnd",
		Date:   "2026-06-15",
		Side:   "sell",
		Symbol: "BND",
		LotID:  "lot-bnd",
		Price:  cliCPAUSD(t, "105.00"),
	}
	sellBND.SetQuantity(planning.WholeShares(100))
	if _, err := h.PostBrokerageTrade(ctx, planning.PostBrokerageTradeRequest{
		Account:  inhAcct.Account.ID,
		Revision: inhAcct.Revision,
		Trade:    sellBND,
	}); err != nil {
		t.Fatalf("PostBrokerageTrade(sell-bnd): %v", err)
	}

	if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID:          "acct-hsa",
			Name:        "Family HSA",
			Owners:      []string{"Alice"},
			Institution: "Fidelity",
			Kind:        "hsa",
			OpenedOn:    "2020-01-01",
			AsOf:        "2026-06-15",
			Balance:     planning.KnownBalance(cliCPAUSD(t, "18500.00")),
		},
	}); err != nil {
		t.Fatalf("SaveInvestmentAccount(acct-hsa): %v", err)
	}
	for _, rec := range []planning.HSAReceipt{
		{
			ID:               "hsa-1",
			HSAAccountID:     "acct-hsa",
			ServiceDate:      "2024-05-01",
			Provider:         "Cascade Dental",
			Amount:           cliCPAUSD(t, "1200.00"),
			ReimbursedAmount: cliCPAUSD(t, "400.00"),
			ReimbursedOn:     "2026-03-01",
		},
		{
			ID:           "hsa-2",
			HSAAccountID: "acct-hsa",
			ServiceDate:  "2026-04-10",
			Provider:     "Pacific Vision",
			Amount:       cliCPAUSD(t, "850.25"),
		},
	} {
		if _, err := h.SaveHSAReceipt(ctx, planning.SaveHSAReceiptRequest{Receipt: rec}); err != nil {
			t.Fatalf("SaveHSAReceipt(%s): %v", rec.ID, err)
		}
	}
}

func assertStrictCPACSPAndOffline(t *testing.T, out string) {
	t.Helper()
	if !strings.HasPrefix(out, "<!doctype html>\n<html lang=\"en\">") {
		t.Fatalf("expected UTF-8 HTML5 prefix, got:\n%.120s", out)
	}
	wantCSPTag := `<meta http-equiv="Content-Security-Policy" content="` + expectedReviewHTMLCSP + `">`
	if !strings.Contains(out, wantCSPTag) {
		t.Fatalf("missing exact strict CSP meta tag %q", wantCSPTag)
	}
	if !strings.Contains(html.UnescapeString(out), expectedReviewHTMLCSP) {
		t.Fatalf("missing exact CSP policy value")
	}
	lower := strings.ToLower(out)
	for _, forbidden := range []string{
		"<script",
		"<iframe",
		"<img",
		"<link",
		"<foreignobject",
		"@import",
		"url(http",
		"http://",
		"https://",
		"href=\"javascript:",
		"href='javascript:",
	} {
		if strings.Contains(lower, forbidden) {
			t.Fatalf("CPA HTML contains forbidden token %q", forbidden)
		}
	}
	if m := cpaHTMLAttrEventRe.FindString(out); m != "" {
		t.Fatalf("CPA HTML contains forbidden event-handler attribute: %q", m)
	}
	if m := cpaHTMLAttrSrcRe.FindString(out); m != "" {
		t.Fatalf("CPA HTML contains forbidden src attribute: %q", m)
	}
	if m := cpaHTMLAttrHrefRe.FindString(out); m != "" {
		t.Fatalf("CPA HTML contains forbidden href attribute: %q", m)
	}
	for _, required := range []string{
		"@media (prefers-color-scheme:dark)",
		"@media print",
		`id="scope-privacy-banner"`,
		planning.ViewScopeAuthorizationBoundaryNotice,
	} {
		if !strings.Contains(out, required) {
			t.Fatalf("CPA HTML missing required content %q", required)
		}
	}
}

func TestPacketCPAHTMLWorkedCase1AndSectionRendering(t *testing.T) {
	ctx := context.Background()
	h, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatalf("WithStore: %v", err)
	}
	seedCLICPAWorkedCase1(t, h)

	pkt, err := h.BuildCPAPacket(ctx, planning.CPAPacketRequest{
		AsOf:    "2026-06-15",
		TaxYear: 2026,
	})
	if err != nil {
		t.Fatalf("BuildCPAPacket: %v", err)
	}
	out, err := RenderCPAPacketHTML(pkt)
	if err != nil {
		t.Fatalf("RenderCPAPacketHTML: %v", err)
	}
	assertStrictCPACSPAndOffline(t, out)

	unescaped := html.UnescapeString(out)
	for _, want := range []string{
		"Tax Year 2026 CPA Packet",
		"before wash-sale adjustments",
		"$41,390.00",
		"$38,100.00",
		"-$200.00",
		"+$3,490.00",
		"+$3,290.00",
		"$412.55",
		"$87.45",
		"$500.00",
		"$400.00",
		"$850.25",
		"$1,650.25",
		"document:1040",
		"document:w2",
	} {
		if !strings.Contains(unescaped, want) {
			t.Fatalf("CPA HTML missing expected Worked Case 1 content %q", want)
		}
	}
}

func TestPacketCPAHTMLWorkedCase3ZeroLeakageAndByteIdentity(t *testing.T) {
	ctx := context.Background()
	h, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatalf("WithStore: %v", err)
	}
	seedCLICPAWorkedCase1(t, h)

	if _, err := h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
		Payload:     planning.HouseholdEntity{ID: "alice", Kind: planning.HouseholdEntityPerson, DisplayName: "Alice Rivera"},
		EffectiveAt: "2024-01-01",
	}); err != nil {
		t.Fatalf("SaveHouseholdEntity(alice): %v", err)
	}
	if _, err := h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
		Payload:     planning.HouseholdEntity{ID: "bob", Kind: planning.HouseholdEntityPerson, DisplayName: "Bob Rivera"},
		EffectiveAt: "2024-01-01",
	}); err != nil {
		t.Fatalf("SaveHouseholdEntity(bob): %v", err)
	}

	sha := strings.Repeat("d", 64)
	if _, err := h.SaveEstateInstrument(ctx, planning.SaveEstateInstrumentRequest{
		EffectiveAt: "2025-01-01",
		Payload: planning.EstateInstrument{
			ID:          "med-poa-canary",
			Kind:        planning.EstateInstrumentMedPOA,
			SubjectRefs: []planning.AssetRef{"entity:alice"},
			Appointments: []planning.EstateAppointment{
				{Role: planning.EstateRoleAgent, EntityRef: "entity:bob", Priority: 1},
			},
		},
	}); err != nil {
		t.Fatalf("SaveEstateInstrument: %v", err)
	}
	if _, err := h.SaveDocumentRef(ctx, planning.SaveDocumentRefRequest{
		EffectiveAt: "2025-01-01",
		Payload: planning.DocumentRef{
			ID:            "doc-med-poa-canary",
			Kind:          planning.DocumentKindPOA,
			POAType:       planning.POATypeMedical,
			Title:         "CANARY_MED_POA_DIRECTIVE",
			URI:           "file:///Users/alice/vault/CANARY_LOCAL_URI.pdf",
			SHA256:        sha,
			EffectiveDate: "2025-01-01",
			LinkedRefs:    []planning.AssetRef{"entity:alice"},
		},
	}); err != nil {
		t.Fatalf("SaveDocumentRef(med_poa): %v", err)
	}
	if _, err := h.SaveManualPosting(ctx, planning.ManualPostingRequest{
		ID:          "canary-fitid-999",
		Destination: "canary-acct-8842",
		Date:        "2026-04-12",
		Payee:       "CANARY_CARD_SWIPE_PHARMACY",
		Amount:      cliCPAUSD(t, "-42.50"),
	}); err != nil {
		t.Fatalf("SaveManualPosting: %v", err)
	}
	if _, err := h.SaveInsurancePolicy(ctx, planning.SaveInsurancePolicyRequest{
		EffectiveAt: "2025-01-01",
		Payload: planning.InsurancePolicy{
			ID:              "pol-canary",
			Kind:            planning.InsurancePolicyTermLife,
			Carrier:         "Beacon Life",
			PolicyNumber:    "CANARY_POL_44210",
			InsuredEntityID: "alice",
			OwnerEntityID:   "alice",
			CoverageAmount:  cliCPAUSD(t, "1000000.00"),
			Deductible:      cliCPAUSD(t, "0.00"),
			AnnualPremium:   cliCPAUSD(t, "1200.00"),
			RenewalDate:     "2027-01-01",
			TermEndDate:     "2040-01-01",
		},
	}); err != nil {
		t.Fatalf("SaveInsurancePolicy: %v", err)
	}
	if _, err := h.SaveDocumentRef(ctx, planning.SaveDocumentRefRequest{
		EffectiveAt: "2026-02-01",
		Payload: planning.DocumentRef{
			ID:            "doc-w2-canary",
			Kind:          planning.DocumentKindW2,
			Title:         "2026 W-2",
			URI:           "file:///Users/alice/vault/CANARY_LOCAL_URI_W2.pdf",
			SHA256:        sha,
			EffectiveDate: "2026-02-01",
			LinkedRefs:    []planning.AssetRef{"entity:alice", "policy:pol-canary"},
		},
	}); err != nil {
		t.Fatalf("SaveDocumentRef(w2): %v", err)
	}
	// Canary 3: Property utility bill with accountNumberLast4, portalUrl, notes.
	if _, err := h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{
		Property: planning.RealEstateProperty{
			ID:                        "canary-home",
			Name:                      "Main Residence",
			Kind:                      "primary_residence",
			Owner:                     "Alice",
			PurchaseDate:              "2020-05-01",
			PrimaryResidenceStartDate: "2020-05-01",
			PrimaryResidenceEndDate:   "2030-05-01",
			PurchasePrice:             cliCPAUSD(t, "400000.00"),
		},
	}); err != nil {
		t.Fatalf("SaveRealEstateProperty: %v", err)
	}
	auto := true
	if _, err := h.SaveEntry(ctx, planning.Entry{
		ID:        "util-elec",
		Kind:      planning.Expense,
		Name:      "City Electric",
		Frequency: planning.Monthly,
		Amount:    cliCPAUSD(t, "150.00"),
		StartDate: "2025-01-01",
		ObligationMeta: &planning.RecurringObligationMeta{
			LinkedPropertyID:   "canary-home",
			Provider:           "City Electric Co",
			AccountNumberLast4: "7391",
			Autopay:            &auto,
			PaymentMethodRef:   "account:canary-acct-8842",
			PortalURL:          "https://CANARY-UTIL.example/pay",
			Notes:              "CANARY_BILL_NOTE",
		},
	}, ""); err != nil {
		t.Fatalf("SaveEntry(util-elec): %v", err)
	}
	// Canary 5: Advisor contact with private notes.
	if _, err := h.SaveAdvisorContact(ctx, planning.SaveAdvisorContactRequest{
		EffectiveAt: "2025-01-01",
		Payload: planning.AdvisorContact{
			ID:         "cpa-contact-1",
			Role:       planning.AdvisorRoleCPA,
			Name:       "Pat CPA",
			Firm:       "Rivera Tax LLP",
			Email:      "pat@example.com",
			Notes:      "CANARY_ADVISOR_PRIVATE_NOTE",
			LinkedRefs: []planning.AssetRef{"entity:alice"},
		},
	}); err != nil {
		t.Fatalf("SaveAdvisorContact: %v", err)
	}
	// Canary 6: OtherAsset with custodyNote.
	if _, err := h.SaveOtherAsset(ctx, planning.SaveOtherAssetRequest{
		EffectiveAt: "2025-01-01",
		Payload: planning.OtherAsset{
			ID:           "gold-coins",
			Name:         "Gold Coins",
			Kind:         planning.OtherAssetCollectible,
			ValuationUSD: cliCPAUSDPtr(t, "5000.00"),
			ValuedAsOf:   "2026-01-01",
			CustodyNote:  "CANARY_CUSTODY_SAFE_LOCATION",
		},
	}); err != nil {
		t.Fatalf("SaveOtherAsset: %v", err)
	}

	pktBefore, err := h.BuildCPAPacket(ctx, planning.CPAPacketRequest{
		AsOf:      "2026-06-15",
		TaxYear:   2026,
		ViewScope: planning.ViewScopeCPA,
	})
	if err != nil {
		t.Fatalf("BuildCPAPacket(before): %v", err)
	}
	htmlBefore, err := RenderCPAPacketHTML(pktBefore)
	if err != nil {
		t.Fatalf("RenderCPAPacketHTML(before): %v", err)
	}
	assertStrictCPACSPAndOffline(t, htmlBefore)

	for _, canary := range []string{
		"CANARY_MED_POA",
		"med-poa-canary",
		"CANARY_LOCAL_URI",
		"CANARY_CARD_SWIPE",
		"canary-fitid",
		"canary-acct-8842",
		"7391",
		"CANARY-UTIL",
		"CANARY_BILL_NOTE",
		"CANARY_POL_44210",
		"pol-canary",
		"CANARY_ADVISOR_PRIVATE_NOTE",
		"CANARY_CUSTODY",
	} {
		if strings.Contains(htmlBefore, canary) {
			t.Fatalf("CPA HTML leaked canary %q", canary)
		}
	}

	// Add 2 extra med_poa instruments & 2 extra medical POA docs -> HTML must be byte-identical.
	for _, suffix := range []string{"1", "2"} {
		if _, err := h.SaveEstateInstrument(ctx, planning.SaveEstateInstrumentRequest{
			EffectiveAt: "2025-03-01",
			Payload: planning.EstateInstrument{
				ID:          "med-poa-extra-" + suffix,
				Kind:        planning.EstateInstrumentMedPOA,
				SubjectRefs: []planning.AssetRef{"entity:bob"},
				Appointments: []planning.EstateAppointment{
					{Role: planning.EstateRoleAgent, EntityRef: "entity:alice", Priority: 1},
				},
			},
		}); err != nil {
			t.Fatalf("SaveEstateInstrument(extra-%s): %v", suffix, err)
		}
		if _, err := h.SaveDocumentRef(ctx, planning.SaveDocumentRefRequest{
			EffectiveAt: "2025-03-01",
			Payload: planning.DocumentRef{
				ID:            "doc-med-poa-extra-" + suffix,
				Kind:          planning.DocumentKindPOA,
				POAType:       planning.POATypeMedical,
				Title:         "Extra Medical POA " + suffix,
				URI:           "file:///Users/alice/vault/med-extra-" + suffix + ".pdf",
				SHA256:        sha,
				EffectiveDate: "2025-03-01",
				LinkedRefs:    []planning.AssetRef{"entity:bob"},
			},
		}); err != nil {
			t.Fatalf("SaveDocumentRef(extra-%s): %v", suffix, err)
		}
	}

	pktAfter, err := h.BuildCPAPacket(ctx, planning.CPAPacketRequest{
		AsOf:      "2026-06-15",
		TaxYear:   2026,
		ViewScope: planning.ViewScopeCPA,
	})
	if err != nil {
		t.Fatalf("BuildCPAPacket(after): %v", err)
	}
	htmlAfter, err := RenderCPAPacketHTML(pktAfter)
	if err != nil {
		t.Fatalf("RenderCPAPacketHTML(after): %v", err)
	}
	if htmlBefore != htmlAfter {
		t.Fatalf("zero-existence-oracle violated: CPA HTML changed after adding excluded med_poa records")
	}
}

func TestPacketCPAHTMLWorkedCase4XSSNegativeControl(t *testing.T) {
	xssScript := `<script>alert(1)</script>`
	xssAttr := `" onmouseover="x`
	xssSVG := `</svg><script>alert(2)</script>`
	xssJS := `javascript:alert(3)`
	combined := xssScript + " " + xssAttr + " " + xssSVG + " " + xssJS

	meta, err := planning.NewScopeProjectionMeta(planning.ViewScopeCPA)
	if err != nil {
		t.Fatalf("NewScopeProjectionMeta: %v", err)
	}
	pkt := planning.CPAPacket{
		SchemaVersion:        planning.CPAPacketSchemaVersion,
		AsOf:                 "2026-06-15",
		TaxYear:              2026,
		WindowStart:          "2026-01-01",
		WindowEnd:            "2026-06-15",
		PacketDigest:         strings.Repeat("a", 64),
		ScopeMeta:            meta,
		NonFabricationNotice: planning.CPANonFabricationNotice,
		RealizedLots: planning.CPARealizedLotsSection{
			Annotation: planning.CPARealizedLotsAnnotation,
			Lots: []planning.CPARealizedLotRow{
				{
					AccountID:      "acct-xss",
					AccountName:    "Brokerage " + combined,
					Institution:    "Bank " + combined,
					TradeID:        "tr-1",
					TradeDate:      "2026-06-15",
					Symbol:         "VTI",
					LotID:          "lot-1",
					Shares:         planning.WholeShares(10),
					Acquired:       "2024-01-01",
					Term:           "long",
					NetProceeds:    cliCPAUSD(t, "1000.00"),
					AllocatedBasis: cliCPAUSD(t, "800.00"),
					RealizedGain:   cliCPAUSD(t, "200.00"),
					Annotation:     planning.CPARealizedLotsAnnotation,
				},
			},
			LongTermNetGain:      cliCPAUSD(t, "200.00"),
			TotalNetProceeds:     cliCPAUSD(t, "1000.00"),
			TotalAllocatedBasis:  cliCPAUSD(t, "800.00"),
			TotalNetRealizedGain: cliCPAUSD(t, "200.00"),
		},
		DividendsAndInterest: planning.CPADividendsAndInterestSection{
			Dividends: []planning.CPADividendRow{
				{
					AccountID:    "acct-xss",
					AccountName:  "DivAcct " + combined,
					Institution:  "DivInst " + combined,
					PaymentID:    "div-xss",
					Date:         "2026-03-20",
					Symbol:       "VTI",
					TaxCharacter: "qualified",
					Amount:       cliCPAUSD(t, "50.00"),
				},
			},
			QualifiedDividends: cliCPAUSD(t, "50.00"),
			TotalDividends:     cliCPAUSD(t, "50.00"),
			Interest: []planning.CPAInterestRow{
				{
					AccountID:   "acct-xss",
					AccountName: "IntAcct " + combined,
					Institution: "IntInst " + combined,
					CreditID:    "int-xss",
					Date:        "2026-04-01",
					Amount:      cliCPAUSD(t, "10.00"),
				},
			},
			TotalInterest: cliCPAUSD(t, "10.00"),
		},
		TaxAdvantagedFlows: planning.CPATaxAdvantagedFlowsSection{
			VerificationNotice: planning.CPATaxAdvantagedVerificationNotice,
			RothConversions: []planning.CPARothConversionFlow{
				{
					FlowID:           "rc-xss",
					Date:             "2026-05-01",
					FromAccountID:    "ira-1",
					FromAccountName:  "IRA " + combined,
					FromAccountKind:  "traditional-ira",
					ToAccountID:      "roth-1",
					ToAccountName:    "Roth " + combined,
					Amount:           cliCPAUSD(t, "1000.00"),
					VerificationNote: "Note " + combined,
				},
			},
			TotalRothConversions: cliCPAUSD(t, "1000.00"),
			Plan529Accounts: []planning.CPA529AccountSummary{
				{
					AccountID:   "529-1",
					AccountName: "529 " + combined,
					Institution: "Inst " + combined,
					Beneficiary: "Child " + combined,
					Owners:      []string{"Alice"},
				},
			},
			Plan529Deposits: []planning.CPA529DepositFlow{
				{
					FlowID:           "dep-xss",
					Date:             "2026-04-01",
					ToAccountID:      "529-1",
					ToAccountName:    "529 " + combined,
					Amount:           cliCPAUSD(t, "500.00"),
					VerificationNote: "Note " + combined,
				},
			},
			Total529Deposits: cliCPAUSD(t, "500.00"),
			Plan401kRothAccounts: []planning.CPA401kRothSummary{
				{
					AccountID:   "401k-1",
					AccountName: "401k " + combined,
					Institution: "Inst " + combined,
					Employer:    "Emp " + combined,
					Owners:      []string{"Alice"},
				},
			},
			EvidenceRecords: []planning.CPADecisionEvidence{
				{
					ID:               "ev-xss",
					Title:            "Ev " + combined,
					Category:         planning.DecisionCategoryTax,
					Status:           planning.DecisionStatusVerified,
					EffectiveAt:      "2026-05-01",
					ReceiptID:        "rcpt-xss",
					Summary:          "Sum " + combined,
					VerificationNote: "Ver " + combined,
				},
			},
		},
		EquityComp: planning.CPAEquityCompSection{
			VestingTranches: []planning.CPAEquityVestRow{
				{
					GrantID:   "rsu-xss",
					Kind:      "rsu",
					Symbol:    "ACME",
					Owner:     "Owner " + combined,
					Employer:  "Emp " + combined,
					GrantDate: "2024-01-01",
					TrancheID: "t-1",
					VestDate:  "2026-03-01",
					Shares:    planning.WholeShares(10),
				},
			},
			ESPPPurchases: []planning.CPAESPPPurchaseRow{
				{
					GrantID:      "espp-xss",
					Symbol:       "ACME",
					Owner:        "Owner " + combined,
					Employer:     "Emp " + combined,
					GrantDate:    "2026-01-01",
					PurchaseDate: "2026-05-01",
					Shares:       planning.WholeShares(5),
				},
			},
		},
		HSAShoebox: planning.CPAHSAShoeboxSection{
			Receipts: []planning.CPAHSAReceiptRow{
				{
					ID:                 "hsa-xss",
					HSAAccountID:       "acct-hsa",
					ServiceDate:        "2026-04-01",
					Provider:           "Clinic " + combined,
					Description:        "Visit " + combined,
					Amount:             cliCPAUSD(t, "100.00"),
					UnreimbursedAmount: cliCPAUSD(t, "100.00"),
				},
			},
			TaxYearIncurred:            cliCPAUSD(t, "100.00"),
			CumulativeUnreimbursedAsOf: cliCPAUSD(t, "100.00"),
		},
		RealEstate: planning.CPARealEstateSection{
			Properties: []planning.CPARealEstatePropertyRow{
				{
					PropertyID:       "home-xss",
					Name:             "Home " + combined,
					Kind:             "primary_residence",
					Owner:            "Owner " + combined,
					PurchaseDate:     "2020-01-01",
					PurchasePriceUSD: cliCPAUSD(t, "400000.00"),
					AdjustedBasisUSD: cliCPAUSD(t, "400000.00"),
					BasisAuditStatus: planning.PropertyBasisAuditDocumented,
				},
			},
		},
		PaycheckAndTax: planning.CPAPaycheckAndTaxSection{
			PaycheckActuals: []planning.CPAPaycheckActualRecord{
				{
					ID:             "pa-xss",
					Title:          "Paycheck " + combined,
					Category:       planning.DecisionCategoryTax,
					Status:         planning.DecisionStatusExecuted,
					EffectiveAt:    "2026-05-01",
					ReceiptID:      "rcpt-pa",
					Summary:        "PaySum " + combined,
					EarnerID:       "alice",
					Metric:         "ytd_federal_withholding",
					ExpectedAmount: cliCPAUSD(t, "5000.00"),
					WindowStart:    "2026-01-01",
					WindowEnd:      "2026-06-15",
				},
			},
			TaxDecisions: []planning.CPADecisionEvidence{
				{
					ID:               "dec-xss",
					Title:            "Decision " + combined,
					Category:         planning.DecisionCategoryTax,
					Status:           planning.DecisionStatusVerified,
					EffectiveAt:      "2026-05-01",
					ReceiptID:        "rcpt-1",
					Summary:          "Summary " + combined,
					VerificationNote: "Note " + combined,
				},
			},
		},
		Documents: []planning.ProjectedDocumentRef{
			{
				ID:            "doc-xss",
				Kind:          planning.DocumentKindW2,
				Title:         "W-2 " + combined,
				SHA256:        strings.Repeat("b", 64),
				EffectiveDate: "2026-02-01",
				TaxYear:       2026,
				LinkedRefs:    []planning.AssetRef{},
			},
		},
		MissingInputs: []string{"document:1040"},
	}

	out, err := RenderCPAPacketHTML(pkt)
	if err != nil {
		t.Fatalf("RenderCPAPacketHTML(xss): %v", err)
	}
	assertStrictCPACSPAndOffline(t, out)

	for _, rawPayload := range []string{xssScript, xssAttr, xssSVG} {
		if strings.Contains(out, rawPayload) {
			t.Fatalf("CPA HTML contains unescaped XSS payload %q", rawPayload)
		}
	}
	for _, escaped := range []string{
		"&lt;script&gt;alert(1)&lt;/script&gt;",
		"&#34; onmouseover=&#34;x",
		"&lt;/svg&gt;&lt;script&gt;alert(2)&lt;/script&gt;",
	} {
		if !strings.Contains(out, escaped) {
			t.Fatalf("CPA HTML missing expected escaped XSS text %q", escaped)
		}
	}

	// Verify UnknownTermNetGain card renders when populated.
	unk := cliCPAUSD(t, "125.50")
	pkt.RealizedLots.UnknownTermNetGain = &unk
	outWithUnk, err := RenderCPAPacketHTML(pkt)
	if err != nil {
		t.Fatalf("RenderCPAPacketHTML(unknown term): %v", err)
	}
	assertStrictCPACSPAndOffline(t, outWithUnk)
	if !strings.Contains(outWithUnk, `data-metric="unknown-term-net-gain"`) || !strings.Contains(html.UnescapeString(outWithUnk), "+$125.50") {
		t.Fatalf("CPA HTML missing UnknownTermNetGain card when populated")
	}
}

func TestCPAPacketHTMLVisibilityPolicyThinDocumentURIRendering(t *testing.T) {
	ctx := context.Background()
	h, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatalf("WithStore: %v", err)
	}
	seedCLICPAWorkedCase1(t, h)

	if _, err := h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
		EffectiveAt: "2024-01-01",
		Payload:     planning.HouseholdEntity{ID: "alice", Kind: planning.HouseholdEntityPerson, DisplayName: "Alice Rivera"},
	}); err != nil {
		t.Fatalf("SaveHouseholdEntity: %v", err)
	}
	const canaryURI = "file:///vault/custom-policy-2026-w2.pdf"
	if _, err := h.SaveDocumentRef(ctx, planning.SaveDocumentRefRequest{
		EffectiveAt: "2026-02-01",
		Payload: planning.DocumentRef{
			ID:            "doc-w2-2026",
			Kind:          planning.DocumentKindW2,
			Title:         "2026 W-2",
			URI:           canaryURI,
			SHA256:        strings.Repeat("c", 64),
			EffectiveDate: "2026-02-01",
			TaxYear:       2026,
			LinkedRefs:    []planning.AssetRef{"entity:alice"},
		},
	}); err != nil {
		t.Fatalf("SaveDocumentRef: %v", err)
	}

	// Custom policy allowing document_uri: engine populates ProjectedDocumentRef.URI,
	// and thin HTML renderer renders the URI column without any ScopeAllows* check.
	pktAllowURI, err := h.BuildCPAPacket(ctx, planning.CPAPacketRequest{
		AsOf:    "2026-06-15",
		TaxYear: 2026,
		VisibilityPolicy: &planning.VisibilityPolicy{
			SchemaVersion:    1,
			BaseScope:        planning.ViewScopeCPA,
			AllowFieldGroups: []planning.VisibilityFieldGroup{planning.VisibilityFieldDocumentURI},
		},
	})
	if err != nil {
		t.Fatalf("BuildCPAPacket(allow document_uri): %v", err)
	}
	if pktAllowURI.ScopeMeta.ViewScope != planning.ViewScopeCustom {
		t.Fatalf("ScopeMeta.ViewScope = %q, want custom", pktAllowURI.ScopeMeta.ViewScope)
	}
	htmlAllowURI, err := RenderCPAPacketHTML(pktAllowURI)
	if err != nil {
		t.Fatalf("RenderCPAPacketHTML(allow document_uri): %v", err)
	}
	assertStrictCPACSPAndOffline(t, htmlAllowURI)
	if !strings.Contains(htmlAllowURI, canaryURI) {
		t.Fatalf("expected custom policy with document_uri allowed to render URI %q", canaryURI)
	}
	if !strings.Contains(htmlAllowURI, "URI (policy-permitted)") {
		t.Fatalf("expected custom policy with document_uri allowed to use 'URI (policy-permitted)' column heading")
	}
	if strings.Contains(htmlAllowURI, "URI (full scope only)") {
		t.Fatalf("expected custom policy HTML not to display legacy 'URI (full scope only)' heading")
	}

	// Custom policy based on full but denying document_uri: engine strips URI,
	// and thin HTML renderer omits URI column and URI value completely.
	pktDenyURI, err := h.BuildCPAPacket(ctx, planning.CPAPacketRequest{
		AsOf:    "2026-06-15",
		TaxYear: 2026,
		VisibilityPolicy: &planning.VisibilityPolicy{
			SchemaVersion:   1,
			BaseScope:       planning.ViewScopeFull,
			DenyFieldGroups: []planning.VisibilityFieldGroup{planning.VisibilityFieldDocumentURI},
		},
	})
	if err != nil {
		t.Fatalf("BuildCPAPacket(deny document_uri): %v", err)
	}
	htmlDenyURI, err := RenderCPAPacketHTML(pktDenyURI)
	if err != nil {
		t.Fatalf("RenderCPAPacketHTML(deny document_uri): %v", err)
	}
	assertStrictCPACSPAndOffline(t, htmlDenyURI)
	if strings.Contains(htmlDenyURI, canaryURI) || strings.Contains(htmlDenyURI, "URI (full scope only)") || strings.Contains(htmlDenyURI, "URI (policy-permitted)") {
		t.Fatalf("expected custom policy denying document_uri to omit URI column and URI value")
	}

	// Legacy full scope preserves the exact "URI (full scope only)" heading.
	pktFull, err := h.BuildCPAPacket(ctx, planning.CPAPacketRequest{
		AsOf:      "2026-06-15",
		TaxYear:   2026,
		ViewScope: planning.ViewScopeFull,
	})
	if err != nil {
		t.Fatalf("BuildCPAPacket(full): %v", err)
	}
	htmlFull, err := RenderCPAPacketHTML(pktFull)
	if err != nil {
		t.Fatalf("RenderCPAPacketHTML(full): %v", err)
	}
	if !strings.Contains(htmlFull, "URI (full scope only)") {
		t.Fatalf("expected legacy full scope HTML to preserve 'URI (full scope only)' heading")
	}

	// All 6 presets render bit-for-bit identical HTML whether selected by ViewScope or VisibilityPolicy.
	for _, scope := range planning.AllViewScopes() {
		pScope, err := h.BuildCPAPacket(ctx, planning.CPAPacketRequest{
			AsOf:      "2026-06-15",
			TaxYear:   2026,
			ViewScope: scope,
		})
		if err != nil {
			t.Fatalf("BuildCPAPacket(scope=%s): %v", scope, err)
		}
		pPolicy, err := h.BuildCPAPacket(ctx, planning.CPAPacketRequest{
			AsOf:             "2026-06-15",
			TaxYear:          2026,
			VisibilityPolicy: &planning.VisibilityPolicy{SchemaVersion: 1, BaseScope: scope},
		})
		if err != nil {
			t.Fatalf("BuildCPAPacket(policy=%s): %v", scope, err)
		}
		h1, err := RenderCPAPacketHTML(pScope)
		if err != nil {
			t.Fatalf("RenderCPAPacketHTML(scope=%s): %v", scope, err)
		}
		h2, err := RenderCPAPacketHTML(pPolicy)
		if err != nil {
			t.Fatalf("RenderCPAPacketHTML(policy=%s): %v", scope, err)
		}
		if h1 != h2 {
			t.Fatalf("CPA HTML drifted for preset %s between viewScope and visibilityPolicy", scope)
		}
	}
}
