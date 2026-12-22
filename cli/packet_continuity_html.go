package cli

import (
	"bytes"
	_ "embed"
	"errors"
	"fmt"
	"html/template"
	"io"
	"strings"

	"github.com/KameronKales/planfi-cli/planning"
)

//go:embed packet_assets/continuity.html
var continuityPacketHTMLDocument string

var continuityPacketHTMLTemplate = template.Must(
	template.New("packet-continuity").Parse(continuityPacketHTMLDocument),
)

// RenderContinuityPacketHTML renders packet into w as a self-contained,
// CSP-hardened offline HTML5 Continuity ("Hit-by-a-Bus") binder with zero
// scripts, zero external resources, and plain HTML-escaped <code> portalUrls.
func RenderContinuityPacketHTML(w io.Writer, packet planning.ContinuityPacket, engineVersion string) error {
	if w == nil {
		return errors.New("continuity packet html writer is required")
	}
	if err := packet.Validate(); err != nil {
		return err
	}
	doc := buildContinuityHTMLDoc(packet, engineVersion)
	return continuityPacketHTMLTemplate.Execute(w, doc)
}

func renderContinuityPacketHTMLString(packet planning.ContinuityPacket, engineVersion string) (string, error) {
	var buf bytes.Buffer
	if err := RenderContinuityPacketHTML(&buf, packet, engineVersion); err != nil {
		return "", err
	}
	return buf.String(), nil
}

type continuityHTMLBalance struct {
	Display string
	Known   bool
}

type continuityHTMLInvestmentAccount struct {
	ID          string
	Name        string
	Kind        string
	Institution string
	Owners      string
	AsOf        string
	Balance     continuityHTMLBalance
}

type continuityHTMLDepositAccount struct {
	AccountID    string
	Status       string
	StatusClass  string
	AutopayLinks []string
}

type continuityHTMLCard struct {
	ID                   string
	Name                 string
	ClosingDay           int
	PaymentDay           int
	AutopayAccountID     string
	AutopayAccountStatus string
	AutopayStatusClass   string
	PrimaryHolder        string
	LinkedBillIDs        []string
}

type continuityHTMLLoan struct {
	ID                 string
	Date               string
	PropertyID         string
	RemainingDebt      string
	MonthlyPI          string
	EscrowBalance      string
	AutopayAccountID   string
	AutopayStatus      string
	AutopayStatusClass string
}

type continuityHTMLOtherAsset struct {
	ID          string
	Kind        string
	Name        string
	Valuation   continuityHTMLBalance
	ValuedAsOf  string
	CostBasis   string
	CustodyNote string
}

type continuityHTMLPropertyMortgage struct {
	LoanID             string
	Status             string
	RemainingDebt      string
	MonthlyPI          string
	AutopayAccountID   string
	AutopayStatus      string
	AutopayStatusClass string
}

type continuityHTMLPropertyBill struct {
	ID                 string
	Name               string
	Provider           string
	AccountNumberLast4 string
	Frequency          string
	Amount             string
	AutopayLabel       string
	AutopayClass       string
	PaymentMethodRef   string
	ResolvedPlumbing   string
	PortalURL          string
	Notes              string
}

type continuityHTMLPropertyGap struct {
	Code       string
	SubjectRef string
	Message    string
}

type continuityHTMLProperty struct {
	ID                     string
	Name                   string
	Kind                   string
	Owner                  string
	PurchaseDate           string
	MarketValue            continuityHTMLBalance
	HasTitling             bool
	TitlingCurrent         string
	TitlingTarget          string
	TitlingFundingStatus   string
	TitlingFundingClass    string
	TitlingVerifiedAsOf    string
	TitlingOwners          string
	Mortgages              []continuityHTMLPropertyMortgage
	RecurringBills         []continuityHTMLPropertyBill
	ActiveBillCount        int
	AnnualizedBills        string
	MonthlyBills           string
	PaymentPlumbingSummary string
	Gaps                   []continuityHTMLPropertyGap
}

type continuityHTMLPolicy struct {
	ID                   string
	Kind                 string
	Carrier              string
	PolicyNumber         string
	EmployerSponsored    bool
	PortabilityWarning   string
	Status               string
	StatusClass          string
	InsuredLabel         string
	OwnerLabel           string
	LinkedAssetRef       string
	Coverage             string
	Deductible           string
	AnnualPremium        string
	RenewalDate          string
	TermEndDate          string
	BeneficiariesSummary string
}

type continuityHTMLAppointment struct {
	Priority       int
	Role           string
	AppointeeLabel string
	WardLabel      string
}

type continuityHTMLFiduciary struct {
	ID              string
	Kind            string
	Label           string
	SubjectsSummary string
	Appointments    []continuityHTMLAppointment
}

type continuityHTMLDocument struct {
	ID            string
	Kind          string
	Title         string
	Status        string
	StatusClass   string
	EffectiveDate string
	ExpiresOn     string
	VerifiedAt    string
	TaxYear       int
	POAType       string
	SHA256        string
	LinkedRefs    []string
	URI           string
}

type continuityHTMLContact struct {
	ID         string
	Role       string
	Name       string
	Firm       string
	Email      string
	Phone      string
	Notes      string
	LinkedRefs []string
}

type continuityHTMLHealthFlag struct {
	Severity      string
	SeverityClass string
	Category      string
	Code          string
	NodeID        string
	Message       string
}

type continuityHTMLDoc struct {
	SchemaVersion               int
	AsOf                        string
	EngineVersion               string
	ViewScope                   string
	AuthorizationBoundaryNotice string
	PolicyOmittedDomains        []string
	Complete                    bool
	MissingInputs               []string

	InvestmentAccounts     []continuityHTMLInvestmentAccount
	DepositAccounts        []continuityHTMLDepositAccount
	Cards                  []continuityHTMLCard
	LenderLoans            []continuityHTMLLoan
	OtherAssets            []continuityHTMLOtherAsset
	HasOtherAssetCostBasis bool
	HasOtherAssetCustody   bool

	Properties   []continuityHTMLProperty
	HasBillNotes bool

	InsurancePolicies []continuityHTMLPolicy
	HasPolicyNumbers  bool

	Fiduciaries []continuityHTMLFiduciary

	Documents       []continuityHTMLDocument
	HasDocumentURIs bool

	AdvisorContacts []continuityHTMLContact
	HasAdvisorNotes bool

	HealthFlags []continuityHTMLHealthFlag
}

func buildContinuityHTMLDoc(p planning.ContinuityPacket, engineVersion string) continuityHTMLDoc {
	doc := continuityHTMLDoc{
		SchemaVersion:               p.SchemaVersion,
		AsOf:                        p.AsOf,
		EngineVersion:               strings.TrimSpace(engineVersion),
		ViewScope:                   string(p.ScopeMeta.ViewScope),
		AuthorizationBoundaryNotice: p.ScopeMeta.AuthorizationBoundaryNotice,
		PolicyOmittedDomains:        p.ScopeMeta.PolicyOmittedDomains,
		Complete:                    p.Completeness.Complete,
		MissingInputs:               p.Completeness.MissingInputs,
	}

	for _, a := range p.AccountsDirectory.InvestmentAccounts {
		doc.InvestmentAccounts = append(doc.InvestmentAccounts, continuityHTMLInvestmentAccount{
			ID:          a.ID,
			Name:        a.Name,
			Kind:        a.Kind,
			Institution: a.Institution,
			Owners:      strings.Join(a.Owners, ", "),
			AsOf:        a.AsOf,
			Balance:     formatContinuityBalance(a.Balance),
		})
	}

	for _, d := range p.AccountsDirectory.DepositAccounts {
		doc.DepositAccounts = append(doc.DepositAccounts, continuityHTMLDepositAccount{
			AccountID:    d.AccountID,
			Status:       d.Status,
			StatusClass:  continuityAutopayStatusClass(d.Status),
			AutopayLinks: d.AutopayLinks,
		})
	}

	for _, c := range p.AccountsDirectory.Cards {
		holder := c.PrimaryHolderName
		if holder != "" && c.PrimaryHolderEntityRef != "" {
			holder = fmt.Sprintf("%s (%s)", holder, c.PrimaryHolderEntityRef)
		} else if holder == "" {
			holder = c.PrimaryHolderEntityRef
		}
		doc.Cards = append(doc.Cards, continuityHTMLCard{
			ID:                   c.ID,
			Name:                 c.Name,
			ClosingDay:           c.ClosingDay,
			PaymentDay:           c.PaymentDay,
			AutopayAccountID:     c.AutopayAccountID,
			AutopayAccountStatus: c.AutopayAccountStatus,
			AutopayStatusClass:   continuityAutopayStatusClass(c.AutopayAccountStatus),
			PrimaryHolder:        holder,
			LinkedBillIDs:        c.LinkedBillIDs,
		})
	}

	for _, l := range p.AccountsDirectory.LenderLoans {
		row := continuityHTMLLoan{
			ID:                 l.ID,
			Date:               l.Date,
			PropertyID:         l.PropertyID,
			AutopayAccountID:   l.AutopayAccountID,
			AutopayStatus:      l.AutopayAccountStatus,
			AutopayStatusClass: continuityAutopayStatusClass(l.AutopayAccountStatus),
		}
		if l.RemainingDebtUSD != nil {
			row.RemainingDebt = formatReviewUSD(*l.RemainingDebtUSD)
		}
		if l.MonthlyPIUSD != nil {
			row.MonthlyPI = formatReviewUSD(*l.MonthlyPIUSD)
		}
		if l.EscrowBalanceUSD != nil {
			row.EscrowBalance = formatReviewUSD(*l.EscrowBalanceUSD)
		}
		doc.LenderLoans = append(doc.LenderLoans, row)
	}

	for _, o := range p.AccountsDirectory.OtherAssets {
		row := continuityHTMLOtherAsset{
			ID:          o.ID,
			Kind:        string(o.Kind),
			Name:        o.Name,
			Valuation:   formatContinuityBalance(o.Valuation),
			ValuedAsOf:  o.ValuedAsOf,
			CustodyNote: o.CustodyNote,
		}
		if o.CostBasisUSD != nil {
			row.CostBasis = formatReviewUSD(*o.CostBasisUSD)
			doc.HasOtherAssetCostBasis = true
		}
		if o.CustodyNote != "" {
			doc.HasOtherAssetCustody = true
		}
		doc.OtherAssets = append(doc.OtherAssets, row)
	}

	for _, prop := range p.Properties {
		hp := continuityHTMLProperty{
			ID:              prop.Property.ID,
			Name:            prop.Property.Name,
			Kind:            prop.Property.Kind,
			Owner:           prop.Property.Owner,
			PurchaseDate:    prop.Property.PurchaseDate,
			MarketValue:     formatContinuityBalance(prop.MarketValue),
			ActiveBillCount: prop.RecurringCostSummary.ActiveBillCount,
			AnnualizedBills: formatReviewUSD(prop.RecurringCostSummary.AnnualizedRecurringBillsUSD),
			MonthlyBills:    formatReviewUSD(prop.RecurringCostSummary.MonthlyEquivalentRecurringBillsUSD),
		}
		if prop.Titling != nil {
			hp.HasTitling = true
			hp.TitlingCurrent = string(prop.Titling.CurrentTitling.Kind)
			hp.TitlingTarget = string(prop.Titling.TargetTitling.Kind)
			hp.TitlingFundingStatus = string(prop.Titling.FundingStatus)
			hp.TitlingFundingClass = continuityFundingStatusClass(prop.Titling.FundingStatus)
			hp.TitlingVerifiedAsOf = prop.Titling.VerifiedAsOf
			hp.TitlingOwners = formatContinuityOwnershipShares(prop.Titling.Owners, prop.Titling.Entities)
		}
		for _, m := range prop.Mortgages {
			hm := continuityHTMLPropertyMortgage{
				LoanID:             m.LoanID,
				Status:             m.Status,
				AutopayAccountID:   m.AutopayAccountID,
				AutopayStatus:      m.AutopayAccountStatus,
				AutopayStatusClass: continuityAutopayStatusClass(m.AutopayAccountStatus),
			}
			if m.RemainingDebtUSD != nil {
				hm.RemainingDebt = formatReviewUSD(*m.RemainingDebtUSD)
			}
			if m.MonthlyPIUSD != nil {
				hm.MonthlyPI = formatReviewUSD(*m.MonthlyPIUSD)
			}
			hp.Mortgages = append(hp.Mortgages, hm)
		}
		for _, b := range prop.RecurringBills {
			autopayLabel, autopayClass := formatContinuityBillAutopay(b.Autopay)
			plumbingDesc := ""
			if b.ResolvedPaymentAccount != nil {
				if b.ResolvedPaymentAccount.ViaCardID != "" {
					plumbingDesc = fmt.Sprintf("via card %s -> %s (%s)", b.ResolvedPaymentAccount.ViaCardID, b.ResolvedPaymentAccount.AccountID, b.ResolvedPaymentAccount.Status)
				} else {
					plumbingDesc = fmt.Sprintf("account %s (%s)", b.ResolvedPaymentAccount.AccountID, b.ResolvedPaymentAccount.Status)
				}
			} else if b.ResolvedCard != nil {
				plumbingDesc = fmt.Sprintf("card %s (no autopay account)", b.ResolvedCard.CardID)
			}
			if b.Notes != "" {
				doc.HasBillNotes = true
			}
			hp.RecurringBills = append(hp.RecurringBills, continuityHTMLPropertyBill{
				ID:                 b.ID,
				Name:               b.Name,
				Provider:           b.Provider,
				AccountNumberLast4: b.AccountNumberLast4,
				Frequency:          string(b.Frequency),
				Amount:             formatReviewUSD(b.AmountUSD),
				AutopayLabel:       autopayLabel,
				AutopayClass:       autopayClass,
				PaymentMethodRef:   b.PaymentMethodRef,
				ResolvedPlumbing:   plumbingDesc,
				PortalURL:          b.PortalURL,
				Notes:              b.Notes,
			})
		}
		hp.PaymentPlumbingSummary = formatContinuityPaymentPlumbing(prop.PaymentPlumbing)
		for _, g := range prop.Gaps {
			hp.Gaps = append(hp.Gaps, continuityHTMLPropertyGap{
				Code:       string(g.Code),
				SubjectRef: g.SubjectRef,
				Message:    g.Message,
			})
		}
		doc.Properties = append(doc.Properties, hp)
	}

	for _, pol := range p.InsurancePolicies {
		if pol.PolicyNumber != "" {
			doc.HasPolicyNumbers = true
		}
		statusClass := "badge-ok"
		if pol.Status == "expired" {
			statusClass = "badge-danger"
		}
		doc.InsurancePolicies = append(doc.InsurancePolicies, continuityHTMLPolicy{
			ID:                   pol.ID,
			Kind:                 string(pol.Kind),
			Carrier:              pol.Carrier,
			PolicyNumber:         pol.PolicyNumber,
			EmployerSponsored:    pol.EmployerSponsored,
			PortabilityWarning:   pol.PortabilityWarning,
			Status:               pol.Status,
			StatusClass:          statusClass,
			InsuredLabel:         formatContinuityEntityIDName(pol.InsuredEntityID, pol.InsuredEntityName),
			OwnerLabel:           formatContinuityEntityIDName(pol.OwnerEntityID, pol.OwnerEntityName),
			LinkedAssetRef:       pol.LinkedAssetRef,
			Coverage:             formatReviewUSD(pol.CoverageAmountUSD),
			Deductible:           formatReviewUSD(pol.DeductibleUSD),
			AnnualPremium:        formatReviewUSD(pol.AnnualPremiumUSD),
			RenewalDate:          pol.RenewalDate,
			TermEndDate:          pol.TermEndDate,
			BeneficiariesSummary: formatContinuityPolicyBeneficiaries(pol.Beneficiaries),
		})
	}

	for _, f := range p.Fiduciaries {
		subParts := make([]string, 0, len(f.Subjects))
		for _, s := range f.Subjects {
			subParts = append(subParts, formatContinuityRefName(string(s.EntityRef), s.DisplayName))
		}
		appts := make([]continuityHTMLAppointment, 0, len(f.Appointments))
		for _, a := range f.Appointments {
			ward := ""
			if a.WardRef != "" {
				ward = formatContinuityRefName(string(a.WardRef), a.WardDisplayName)
			}
			appts = append(appts, continuityHTMLAppointment{
				Priority:       a.Priority,
				Role:           string(a.Role),
				AppointeeLabel: formatContinuityRefName(string(a.EntityRef), a.DisplayName),
				WardLabel:      ward,
			})
		}
		doc.Fiduciaries = append(doc.Fiduciaries, continuityHTMLFiduciary{
			ID:              f.ID,
			Kind:            string(f.Kind),
			Label:           f.Label,
			SubjectsSummary: strings.Join(subParts, ", "),
			Appointments:    appts,
		})
	}

	for _, d := range p.Documents {
		if d.URI != "" {
			doc.HasDocumentURIs = true
		}
		refs := make([]string, 0, len(d.LinkedRefs))
		for _, r := range d.LinkedRefs {
			refs = append(refs, string(r))
		}
		doc.Documents = append(doc.Documents, continuityHTMLDocument{
			ID:            d.ID,
			Kind:          string(d.Kind),
			Title:         d.Title,
			Status:        d.Status,
			StatusClass:   continuityDocStatusClass(d.Status),
			EffectiveDate: d.EffectiveDate,
			ExpiresOn:     d.ExpiresOn,
			VerifiedAt:    d.VerifiedAt,
			TaxYear:       d.TaxYear,
			POAType:       string(d.POAType),
			SHA256:        d.SHA256,
			LinkedRefs:    refs,
			URI:           d.URI,
		})
	}

	for _, c := range p.AdvisorContacts {
		if c.Notes != "" {
			doc.HasAdvisorNotes = true
		}
		refs := make([]string, 0, len(c.LinkedRefs))
		for _, r := range c.LinkedRefs {
			refs = append(refs, string(r))
		}
		doc.AdvisorContacts = append(doc.AdvisorContacts, continuityHTMLContact{
			ID:         c.ID,
			Role:       string(c.Role),
			Name:       c.Name,
			Firm:       c.Firm,
			Email:      c.Email,
			Phone:      c.Phone,
			Notes:      c.Notes,
			LinkedRefs: refs,
		})
	}

	for _, fl := range p.HealthFlags {
		doc.HealthFlags = append(doc.HealthFlags, continuityHTMLHealthFlag{
			Severity:      string(fl.Severity),
			SeverityClass: continuitySeverityClass(fl.Severity),
			Category:      string(fl.Category),
			Code:          fl.Code,
			NodeID:        fl.NodeID,
			Message:       fl.Message,
		})
	}

	return doc
}

func formatContinuityBalance(b planning.Balance) continuityHTMLBalance {
	if v, ok := b.Value(); ok {
		return continuityHTMLBalance{Display: formatReviewUSD(v), Known: true}
	}
	return continuityHTMLBalance{Display: "Unavailable", Known: false}
}

func formatContinuityBpsPercent(bps int) string {
	return fmt.Sprintf("%d.%02d%%", bps/100, bps%100)
}

func formatContinuityEntityIDName(id, name string) string {
	if name != "" {
		return fmt.Sprintf("%s (%s)", name, id)
	}
	return id
}

func formatContinuityRefName(ref, name string) string {
	if name != "" {
		return fmt.Sprintf("%s (%s)", name, ref)
	}
	return ref
}

func formatContinuityOwnershipShares(owners []planning.OwnershipShare, entities []planning.HouseholdEntity) string {
	if len(owners) == 0 {
		return ""
	}
	names := make(map[string]string, len(entities))
	for _, e := range entities {
		if ref, err := e.Ref(); err == nil {
			names[string(ref)] = e.DisplayName
		}
	}
	parts := make([]string, 0, len(owners))
	for _, o := range owners {
		label := formatContinuityRefName(string(o.EntityRef), names[string(o.EntityRef)])
		parts = append(parts, fmt.Sprintf("%s %s", label, formatContinuityBpsPercent(o.Bps)))
	}
	return strings.Join(parts, "; ")
}

func formatContinuityPolicyBeneficiaries(b *planning.ContinuityPolicyBeneficiaries) string {
	if b == nil {
		return ""
	}
	var sections []string
	if len(b.Primary) > 0 {
		parts := make([]string, 0, len(b.Primary))
		for _, s := range b.Primary {
			parts = append(parts, fmt.Sprintf("%s %s", formatContinuityEntityIDName(s.EntityID, s.DisplayName), formatContinuityBpsPercent(s.Bps)))
		}
		sections = append(sections, "Primary: "+strings.Join(parts, ", "))
	}
	if len(b.Contingent) > 0 {
		parts := make([]string, 0, len(b.Contingent))
		for _, s := range b.Contingent {
			parts = append(parts, fmt.Sprintf("%s %s", formatContinuityEntityIDName(s.EntityID, s.DisplayName), formatContinuityBpsPercent(s.Bps)))
		}
		sections = append(sections, "Contingent: "+strings.Join(parts, ", "))
	}
	return strings.Join(sections, " | ")
}

func formatContinuityBillAutopay(autopay *bool) (string, string) {
	if autopay == nil {
		return "Unset", "badge-warn"
	}
	if *autopay {
		return "Yes", "badge-ok"
	}
	return "No", "badge-neutral"
}

func formatContinuityPaymentPlumbing(p planning.PropertyPaymentPlumbing) string {
	var parts []string
	if len(p.Accounts) > 0 {
		accts := make([]string, 0, len(p.Accounts))
		for _, a := range p.Accounts {
			if a.ViaCardID != "" {
				accts = append(accts, fmt.Sprintf("%s (%s via card %s)", a.AccountID, a.Status, a.ViaCardID))
			} else {
				accts = append(accts, fmt.Sprintf("%s (%s)", a.AccountID, a.Status))
			}
		}
		parts = append(parts, "Accounts: "+strings.Join(accts, ", "))
	}
	if len(p.Cards) > 0 {
		cards := make([]string, 0, len(p.Cards))
		for _, c := range p.Cards {
			if c.AutopayAccountID != "" {
				cards = append(cards, fmt.Sprintf("%s [%s -> %s]", c.Name, c.CardID, c.AutopayAccountID))
			} else {
				cards = append(cards, fmt.Sprintf("%s [%s, no autopay]", c.Name, c.CardID))
			}
		}
		parts = append(parts, "Cards: "+strings.Join(cards, ", "))
	}
	return strings.Join(parts, " | ")
}

func continuityAutopayStatusClass(status string) string {
	switch status {
	case "known":
		return "badge-ok"
	case "declared_only":
		return "badge-warn"
	case "unconfigured":
		return "badge-danger"
	default:
		return "badge-neutral"
	}
}

func continuityFundingStatusClass(status planning.OwnershipFundingStatus) string {
	switch status {
	case planning.OwnershipFundingFunded:
		return "badge-ok"
	case planning.OwnershipFundingPending:
		return "badge-warn"
	default:
		return "badge-neutral"
	}
}

func continuityDocStatusClass(status string) string {
	switch status {
	case "current":
		return "badge-ok"
	case "unverified":
		return "badge-warn"
	case "expired":
		return "badge-danger"
	default:
		return "badge-neutral"
	}
}

func continuitySeverityClass(sev planning.GraphHealthFlagSeverity) string {
	switch sev {
	case planning.GraphFlagSeverityAction:
		return "badge-danger"
	case planning.GraphFlagSeverityWarning:
		return "badge-warn"
	default:
		return "badge-info"
	}
}
