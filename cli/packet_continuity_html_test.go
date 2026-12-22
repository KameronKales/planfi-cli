package cli

import (
	"bytes"
	"context"
	"html"
	"regexp"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/planning"
)

const expectedPacketContinuityCSP = "default-src 'none'; style-src 'unsafe-inline'; script-src 'none'; img-src 'none'; connect-src 'none'; font-src 'none'; base-uri 'none'; form-action 'none'"

var (
	htmlInlineEventAttrRe = regexp.MustCompile(`(?i)<[^>]*\son[a-z]+\s*=`)
	htmlLinkOrHrefAttrRe  = regexp.MustCompile(`(?i)(?:<a[\s>]|<[^>]*\shref\s*=|<[^>]*\ssrc\s*=|<[^>]*\saction\s*=|<link[\s>]|<img[\s>]|<iframe[\s>]|<foreignobject[\s>]|@import|\burl\s*\()`)
)

func boolPtrContinuity(v bool) *bool { return &v }

func usdPtrContinuity(cents int64) *planning.USD {
	u := planning.USDFromCents(cents)
	return &u
}

func TestPacketContinuityHTMLAllSectionsAndWorkedCase3ExecutorNegativeControl(t *testing.T) {
	ctx := context.Background()
	h, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatalf("WithStore: %v", err)
	}

	// Seed a comprehensive synthetic household covering all 7 sections and Worked Case 3 canaries.
	for _, ent := range []planning.HouseholdEntity{
		{ID: "alice", Kind: planning.HouseholdEntityPerson, DisplayName: "Alice Example"},
		{ID: "bob", Kind: planning.HouseholdEntityPerson, DisplayName: "Bob Example"},
		{ID: "child", Kind: planning.HouseholdEntityPerson, DisplayName: "Charlie Example"},
		{ID: "family-trust", Kind: planning.HouseholdEntityTrust, DisplayName: "Example Family Revocable Trust"},
	} {
		if _, err := h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
			Payload:     ent,
			EffectiveAt: "2025-01-01",
		}); err != nil {
			t.Fatalf("SaveHouseholdEntity(%s): %v", ent.ID, err)
		}
	}

	for _, inst := range []planning.EstateInstrument{
		{
			ID:          "rev-trust",
			Kind:        planning.EstateInstrumentRevocableTrust,
			SubjectRefs: []planning.AssetRef{"entity:family-trust"},
			Appointments: []planning.EstateAppointment{
				{Role: planning.EstateRoleGrantor, EntityRef: "entity:alice", Priority: 1},
				{Role: planning.EstateRoleTrustee, EntityRef: "entity:alice", Priority: 1},
				{Role: planning.EstateRoleSuccessorTrustee, EntityRef: "entity:bob", Priority: 2},
			},
		},
		{
			ID:          "family-will",
			Kind:        planning.EstateInstrumentWill,
			SubjectRefs: []planning.AssetRef{"entity:alice"},
			Appointments: []planning.EstateAppointment{
				{Role: planning.EstateRoleExecutor, EntityRef: "entity:bob", Priority: 1},
				{Role: planning.EstateRoleGuardian, EntityRef: "entity:bob", Priority: 1, WardRef: "entity:child"},
			},
		},
		{
			ID:          "fin-poa",
			Kind:        planning.EstateInstrumentFinPOA,
			SubjectRefs: []planning.AssetRef{"entity:alice"},
			Appointments: []planning.EstateAppointment{
				{Role: planning.EstateRoleAgent, EntityRef: "entity:bob", Priority: 1},
			},
		},
		{
			ID:          "med-poa-canary",
			Kind:        planning.EstateInstrumentMedPOA,
			SubjectRefs: []planning.AssetRef{"entity:alice"},
			Appointments: []planning.EstateAppointment{
				{Role: planning.EstateRoleAgent, EntityRef: "entity:bob", Priority: 1},
			},
		},
	} {
		if _, err := h.SaveEstateInstrument(ctx, planning.SaveEstateInstrumentRequest{
			Payload:     inst,
			EffectiveAt: "2025-01-15",
		}); err != nil {
			t.Fatalf("SaveEstateInstrument(%s): %v", inst.ID, err)
		}
	}

	if _, err := h.SaveInvestmentAccount(ctx, planning.SaveInvestmentAccountRequest{
		Account: planning.InvestmentAccount{
			ID:          "acct-taxable",
			Name:        "Joint Taxable Brokerage",
			Owners:      []string{"Alice", "Bob"},
			Institution: "Vanguard",
			Kind:        "brokerage",
			AsOf:        "2026-06-15",
			Balance:     planning.KnownBalance(planning.USDFromCents(25_000_000)),
		},
	}); err != nil {
		t.Fatalf("SaveInvestmentAccount: %v", err)
	}

	if _, err := h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{
		Property: planning.RealEstateProperty{
			ID:                        "home",
			Name:                      "Primary Residence",
			Kind:                      "primary_residence",
			Owner:                     "Family Trust",
			PurchaseDate:              "2020-05-01",
			PrimaryResidenceStartDate: "2020-05-01",
			PrimaryResidenceEndDate:   "2030-05-01",
			PurchasePrice:             planning.USDFromCents(40_000_000),
		},
	}); err != nil {
		t.Fatalf("SaveRealEstateProperty: %v", err)
	}

	if _, err := h.SaveLenderLoan(ctx, planning.LenderLoan{
		ID:               "mort-home",
		Date:             "2020-05-01",
		Principal:        planning.USDFromCents(25_000_000),
		MonthlyPI:        usdPtrContinuity(150_000),
		PropertyID:       "home",
		AutopayAccountID: "acct-checking",
	}); err != nil {
		t.Fatalf("SaveLenderLoan: %v", err)
	}

	if _, err := h.SaveCard(ctx, planning.SaveCardRequest{
		ID:                     "card-1",
		Name:                   "Household Rewards Card",
		ClosingDay:             15,
		PaymentDay:             10,
		PrimaryHolderEntityRef: "entity:alice",
	}); err != nil {
		t.Fatalf("SaveCard: %v", err)
	}

	if _, err := h.SaveEntry(ctx, planning.Entry{
		ID:        "util-elec",
		Name:      "Home Electric Utility",
		Kind:      planning.Expense,
		Frequency: planning.Monthly,
		StartDate: "2024-01-01",
		Category:  "utilities",
		Amount:    planning.USDFromCents(18_500),
		ObligationMeta: &planning.RecurringObligationMeta{
			LinkedPropertyID:   "home",
			Provider:           "Metro Electric",
			AccountNumberLast4: "7391",
			Autopay:            boolPtrContinuity(true),
			PaymentMethodRef:   "account:acct-checking",
			PortalURL:          "https://CANARY-UTIL.example/pay",
			Notes:              "CANARY_BILL_NOTE",
		},
	}, ""); err != nil {
		t.Fatalf("SaveEntry: %v", err)
	}

	// Bank/card posting canary (must NEVER leak into executor HTML).
	if _, err := h.SaveManualPosting(ctx, planning.ManualPostingRequest{
		ID:          "canary-fitid-999",
		Destination: "canary-acct-8842",
		Date:        "2026-06-10",
		Payee:       "CANARY_CARD_SWIPE_PHARMACY",
		Amount:      planning.USDFromCents(-4250),
	}); err != nil {
		t.Fatalf("SaveManualPosting: %v", err)
	}

	if _, err := h.SaveOtherAsset(ctx, planning.SaveOtherAssetRequest{
		Payload: planning.OtherAsset{
			ID:           "car",
			Kind:         planning.OtherAssetVehicle,
			Name:         "Family Minivan",
			ValuationUSD: usdPtrContinuity(0),
			ValuedAsOf:   "2026-06-01",
			CustodyNote:  "CANARY_CUSTODY_SAFE_LOCATION",
		},
		EffectiveAt: "2026-06-01",
	}); err != nil {
		t.Fatalf("SaveOtherAsset: %v", err)
	}

	if _, err := h.SaveInsurancePolicy(ctx, planning.SaveInsurancePolicyRequest{
		Payload: planning.InsurancePolicy{
			ID:                "pol-life-emp",
			Kind:              planning.InsurancePolicyTermLife,
			Carrier:           "GroupLife Corp",
			PolicyNumber:      "CANARY_POL_44210",
			EmployerSponsored: true,
			InsuredEntityID:   "alice",
			OwnerEntityID:     "alice",
			CoverageAmount:    planning.USDFromCents(50_000_000),
			Deductible:        planning.USD{},
			AnnualPremium:     planning.USDFromCents(45_000),
			RenewalDate:       "2026-12-31",
			TermEndDate:       "2030-12-31",
			Beneficiaries: &planning.PolicyBeneficiaries{
				Primary: []planning.PolicyBeneficiaryShare{{EntityID: "bob", Bps: 10000}},
			},
		},
		EffectiveAt: "2025-01-01",
	}); err != nil {
		t.Fatalf("SaveInsurancePolicy: %v", err)
	}

	if _, err := h.SaveDocumentRef(ctx, planning.SaveDocumentRefRequest{
		Payload: planning.DocumentRef{
			ID:            "doc-med-poa",
			Kind:          planning.DocumentKindPOA,
			POAType:       planning.POATypeMedical,
			Title:         "CANARY_MED_POA_DIRECTIVE",
			URI:           "file:///Users/alice/vault/CANARY_LOCAL_URI.pdf",
			SHA256:        "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
			EffectiveDate: "2025-01-15",
			LinkedRefs:    []planning.AssetRef{"entity:alice"},
		},
		EffectiveAt: "2025-01-15",
	}); err != nil {
		t.Fatalf("SaveDocumentRef: %v", err)
	}

	if _, err := h.SaveAdvisorContact(ctx, planning.SaveAdvisorContactRequest{
		Payload: planning.AdvisorContact{
			ID:         "adv-cpa",
			Role:       planning.AdvisorRoleCPA,
			Name:       "Pat Tax",
			Firm:       "Tax Partners LLP",
			Email:      "pat@tax.example",
			Phone:      "555-0100",
			Notes:      "CANARY_ADVISOR_PRIVATE_NOTE",
			LinkedRefs: []planning.AssetRef{"entity:alice"},
		},
		EffectiveAt: "2025-01-01",
	}); err != nil {
		t.Fatalf("SaveAdvisorContact: %v", err)
	}

	pkt, err := h.BuildContinuityPacket(ctx, planning.ContinuityPacketRequest{
		AsOf: "2026-06-15",
	})
	if err != nil {
		t.Fatalf("BuildContinuityPacket: %v", err)
	}

	out, err := renderContinuityPacketHTMLString(pkt, "v1.0.0-test")
	if err != nil {
		t.Fatalf("renderContinuityPacketHTMLString: %v", err)
	}

	// Exact HTML5 prefix & strict CSP meta header from cli/review_assets/digest.html.
	if !strings.HasPrefix(out, "<!doctype html>\n<html lang=\"en\">") {
		t.Fatalf("expected UTF-8 HTML5 document prefix, got:\n%.120s", out)
	}
	if !strings.Contains(out, `<meta http-equiv="Content-Security-Policy" content="`+expectedPacketContinuityCSP+`">`) {
		t.Fatalf("missing exact strict CSP meta tag")
	}
	if !strings.Contains(html.UnescapeString(out), expectedPacketContinuityCSP) {
		t.Fatalf("missing exact CSP policy string")
	}

	// Zero scripts, zero inline event handlers, zero <a href=...> or external resource attributes.
	if strings.Contains(strings.ToLower(out), "<script") {
		t.Fatalf("Continuity HTML must contain zero <script> tags")
	}
	if htmlInlineEventAttrRe.MatchString(out) {
		t.Fatalf("Continuity HTML must contain zero inline on*= event attributes")
	}
	if m := htmlLinkOrHrefAttrRe.FindString(out); m != "" {
		t.Fatalf("Continuity HTML must contain zero links/external resource attributes, matched %q", m)
	}

	// Light/dark + print CSS, Scope/Privacy Banner, all 7 sections, known $0.00 vs Unavailable, portability warning.
	for _, want := range []string{
		"@media (prefers-color-scheme:dark)",
		"@media print",
		`id="scope-privacy-banner"`,
		planning.ViewScopeAuthorizationBoundaryNotice,
		`id="accounts-directory"`,
		`id="properties"`,
		`id="insurance-policies"`,
		`id="fiduciaries"`,
		`id="documents"`,
		`id="advisor-contacts"`,
		`id="health-flags"`,
		"$0.00",
		"Unavailable",
		planning.ContinuityEmployerPortabilityWarning,
		"CANARY_POL_44210",
		"CANARY_CUSTODY_SAFE_LOCATION",
		"<code>7391</code>",
		"<code>https://CANARY-UTIL.example/pay</code>",
		"CANARY_MED_POA_DIRECTIVE",
		"100.00%",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("Continuity HTML missing expected token %q", want)
		}
	}

	// Worked Case 3 executor negative control: 0 bytes of restricted fields in rendered HTML.
	for _, forbidden := range []string{
		"CANARY_CARD_SWIPE",
		"canary-fitid-999",
		"canary-acct-8842",
		"CANARY_LOCAL_URI",
		"file:///Users/alice",
		"CANARY_ADVISOR_PRIVATE_NOTE",
		"CANARY_BILL_NOTE",
		"<a ",
		"href=",
	} {
		if strings.Contains(out, forbidden) {
			t.Errorf("Continuity HTML leaked forbidden executor canary %q", forbidden)
		}
	}
}

func TestPacketContinuityHTMLWorkedCase4XSSAndCSPNegativeControls(t *testing.T) {
	xssScript := `<script>alert(1)</script>`
	xssAttr := `" onmouseover="x`
	xssSVG := `</svg><script>alert(2)</script>`
	xssJS := `javascript:alert(3)`
	xssAll := xssScript + " " + xssAttr + " " + xssSVG

	scopeMeta, err := planning.NewScopeProjectionMeta(planning.ViewScopeExecutor)
	if err != nil {
		t.Fatalf("NewScopeProjectionMeta: %v", err)
	}

	pkt := planning.ContinuityPacket{
		SchemaVersion: planning.ContinuityPacketSchemaVersion,
		AsOf:          "2026-06-15",
		ScopeMeta:     scopeMeta,
		Completeness: planning.ContinuityPacketCompleteness{
			Complete:      false,
			MissingInputs: []string{"property:home-" + xssAttr},
		},
		AccountsDirectory: planning.ContinuityAccountsDirectory{
			InvestmentAccounts: []planning.ContinuityInvestmentAccount{
				{
					ID:          "acct-1",
					Name:        "Brokerage " + xssAll,
					Kind:        "brokerage",
					Institution: "Custodian " + xssAll,
					Owners:      []string{"Alice " + xssAll},
					AsOf:        "2026-06-15",
					Balance:     planning.KnownBalance(planning.USDFromCents(100_000)),
				},
			},
			DepositAccounts: []planning.ContinuityDepositAccount{
				{
					AccountID:    "acct-checking-" + xssAttr,
					Status:       "known",
					AutopayLinks: []string{"bill:util-" + xssScript},
				},
			},
			Cards: []planning.ContinuityCardAccount{
				{
					ID:                   "card-1",
					Name:                 "Card " + xssAll,
					ClosingDay:           15,
					PaymentDay:           10,
					AutopayAccountID:     "acct-checking",
					AutopayAccountStatus: "known",
					PrimaryHolderName:    "Alice " + xssAll,
					LinkedBillIDs:        []string{"util-1"},
				},
			},
			LenderLoans: []planning.ContinuityLenderLoan{
				{
					ID:                   "loan-1",
					Date:                 "2020-01-01",
					PropertyID:           "home",
					RemainingDebtUSD:     usdPtrContinuity(1_000_000),
					AutopayAccountID:     "acct-checking",
					AutopayAccountStatus: "known",
				},
			},
			OtherAssets: []planning.ContinuityOtherAsset{
				{
					ID:          "asset-1",
					Kind:        planning.OtherAssetVehicle,
					Name:        "Vehicle " + xssAll,
					Valuation:   planning.KnownBalance(planning.USD{}),
					ValuedAsOf:  "2026-06-01",
					CustodyNote: "Safe " + xssAll,
				},
			},
		},
		Properties: []planning.ContinuityPropertySection{
			{
				Property: planning.PropertyIdentitySummary{
					ID:           "home-" + xssAttr,
					Name:         "Home " + xssAll,
					Kind:         "primary_residence",
					Owner:        "Owner " + xssAll,
					PurchaseDate: "2020-05-01",
				},
				Mortgages: []planning.PropertyMortgageSummary{},
				RecurringBills: []planning.PropertyBillSummary{
					{
						ID:                 "util-1",
						Name:               "Electric " + xssAll,
						Frequency:          planning.Monthly,
						AmountUSD:          planning.USDFromCents(12_500),
						Provider:           "Utility " + xssAll,
						AccountNumberLast4: "7391",
						Autopay:            boolPtrContinuity(true),
						PaymentMethodRef:   "account:acct-checking",
						PortalURL:          xssJS + " " + xssScript + " " + xssAttr,
					},
				},
				RecurringCostSummary: planning.PropertyRecurringCostSummary{
					ActiveBillCount:                    1,
					AnnualizedRecurringBillsUSD:        planning.USDFromCents(150_000),
					MonthlyEquivalentRecurringBillsUSD: planning.USDFromCents(12_500),
					CategoryBreakdown:                  []planning.PropertyBillCategorySummary{},
				},
				PaymentPlumbing: planning.PropertyPaymentPlumbing{
					Accounts: []planning.PropertyPaymentAccountRef{},
					Cards:    []planning.PropertyPaymentCardRef{},
				},
				Gaps: []planning.PropertyGap{
					{
						Code:       planning.PropertyGapMissingDeed,
						SubjectRef: "property:home",
						Message:    "Gap " + xssAll,
					},
				},
			},
		},
		InsurancePolicies: []planning.ContinuityInsurancePolicy{
			{
				ID:                 "pol-1",
				Kind:               planning.InsurancePolicyTermLife,
				Carrier:            "Carrier " + xssAll,
				PolicyNumber:       "POL-" + xssAll,
				EmployerSponsored:  true,
				PortabilityWarning: planning.ContinuityEmployerPortabilityWarning,
				Status:             "active",
				InsuredEntityID:    "alice",
				InsuredEntityName:  "Alice " + xssAll,
				OwnerEntityID:      "alice",
				OwnerEntityName:    "Alice " + xssAll,
				CoverageAmountUSD:  planning.USDFromCents(50_000_000),
				AnnualPremiumUSD:   planning.USDFromCents(50_000),
				RenewalDate:        "2026-12-31",
				Beneficiaries: &planning.ContinuityPolicyBeneficiaries{
					Primary: []planning.ContinuityBeneficiaryShare{
						{EntityID: "bob", DisplayName: "Bob " + xssAll, Bps: 10000},
					},
				},
			},
		},
		Fiduciaries: []planning.ContinuityFiduciaryInstrument{
			{
				ID:    "will-" + xssAttr,
				Kind:  planning.EstateInstrumentWill,
				Label: "Will " + xssAll,
				Subjects: []planning.ContinuityFiduciarySubject{
					{EntityRef: "entity:alice", DisplayName: "Alice " + xssAll},
				},
				Appointments: []planning.ContinuityFiduciaryAppointment{
					{
						Role:        planning.EstateRoleExecutor,
						Priority:    1,
						EntityRef:   "entity:bob",
						DisplayName: "Bob " + xssAll,
					},
				},
			},
		},
		Documents: []planning.ContinuityDocumentEntry{
			{
				ID:            "doc-1",
				Kind:          planning.DocumentKindWill,
				Title:         "Doc " + xssAll,
				SHA256:        "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
				EffectiveDate: "2025-01-15",
				LinkedRefs:    []planning.AssetRef{"entity:alice"},
				Status:        "current",
			},
		},
		AdvisorContacts: []planning.ProjectedAdvisorContact{
			{
				ID:         "adv-1",
				Role:       planning.AdvisorRoleCPA,
				Name:       "Advisor " + xssAll,
				Firm:       "Firm " + xssAll,
				Email:      "adv@example.test",
				Phone:      "555-0101 " + xssAttr,
				LinkedRefs: []planning.AssetRef{"entity:alice"},
			},
		},
		HealthFlags: []planning.GraphHealthFlag{
			{
				Code:     "missing_property_deed",
				Severity: planning.GraphFlagSeverityWarning,
				Category: planning.GraphFlagCategoryDocuments,
				NodeID:   "property:home",
				Message:  "Flag " + xssAll,
			},
		},
	}

	var buf bytes.Buffer
	if err := RenderContinuityPacketHTML(&buf, pkt, "v1.0.0 "+xssScript); err != nil {
		t.Fatalf("RenderContinuityPacketHTML: %v", err)
	}
	out := buf.String()

	if !strings.Contains(out, `<meta http-equiv="Content-Security-Policy" content="`+expectedPacketContinuityCSP+`">`) {
		t.Fatalf("missing exact strict CSP meta tag")
	}
	if strings.Contains(strings.ToLower(out), "<script") {
		t.Fatalf("rendered HTML contains forbidden <script tag")
	}
	if htmlInlineEventAttrRe.MatchString(out) {
		t.Fatalf("rendered HTML contains forbidden inline on*= attribute")
	}
	if m := htmlLinkOrHrefAttrRe.FindString(out); m != "" {
		t.Fatalf("rendered HTML contains forbidden link/href/external resource pattern %q", m)
	}
	for _, unescaped := range []string{
		xssScript,
		xssAttr,
		xssSVG,
		`href="javascript:`,
		`<foreignObject`,
	} {
		if strings.Contains(out, unescaped) {
			t.Errorf("rendered HTML contains unescaped XSS payload %q", unescaped)
		}
	}

	// Verify payloads were HTML-escaped and portalUrl stays strictly inside <code>.
	for _, escaped := range []string{
		"&lt;script&gt;alert(1)&lt;/script&gt;",
		"&#34; onmouseover=&#34;x",
		"&lt;/svg&gt;&lt;script&gt;alert(2)&lt;/script&gt;",
		"<code>javascript:alert(3) &lt;script&gt;alert(1)&lt;/script&gt; &#34; onmouseover=&#34;x</code>",
	} {
		if !strings.Contains(out, escaped) {
			t.Errorf("expected HTML-escaped content %q", escaped)
		}
	}
}

func TestPacketContinuityHTMLEmptyAndFailClosedValidation(t *testing.T) {
	scopeMeta, err := planning.NewScopeProjectionMeta(planning.ViewScopeExecutor)
	if err != nil {
		t.Fatalf("NewScopeProjectionMeta: %v", err)
	}
	emptyPkt := planning.ContinuityPacket{
		SchemaVersion: planning.ContinuityPacketSchemaVersion,
		AsOf:          "2026-06-15",
		ScopeMeta:     scopeMeta,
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

	out, err := renderContinuityPacketHTMLString(emptyPkt, "")
	if err != nil {
		t.Fatalf("renderContinuityPacketHTMLString(empty): %v", err)
	}
	out2, err := renderContinuityPacketHTMLString(emptyPkt, "")
	if err != nil {
		t.Fatalf("renderContinuityPacketHTMLString(empty #2): %v", err)
	}
	if out != out2 {
		t.Fatalf("expected byte-identical deterministic continuity HTML across repeated renders")
	}
	if err := RenderContinuityPacketHTML(nil, emptyPkt, ""); err == nil {
		t.Fatalf("expected error on nil writer")
	}
	if !strings.Contains(out, `<meta http-equiv="Content-Security-Policy" content="`+expectedPacketContinuityCSP+`">`) {
		t.Fatalf("empty continuity HTML missing exact CSP meta tag")
	}

	// Forged URI under executor scope must fail closed in RenderContinuityPacketHTML.
	badPkt := emptyPkt
	badPkt.Documents = []planning.ContinuityDocumentEntry{
		{
			ID:            "doc-leak",
			Kind:          planning.DocumentKindWill,
			Title:         "Will",
			URI:           "file:///Users/alice/secret.pdf",
			SHA256:        "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
			EffectiveDate: "2025-01-01",
			LinkedRefs:    []planning.AssetRef{},
			Status:        "current",
		},
	}
	if _, err := renderContinuityPacketHTMLString(badPkt, ""); err == nil {
		t.Fatalf("expected RenderContinuityPacketHTML to fail closed on forged URI under executor scope")
	}
}
