package cli

import (
	"bytes"
	_ "embed"
	"html/template"
	"io"
	"strings"

	"github.com/KameronKales/planfi-cli/planning"
)

//go:embed packet_assets/cpa.html
var cpaPacketDocument string

var cpaPacketTemplate = template.Must(template.New("cpa-packet").Parse(cpaPacketDocument))

type cpaHTMLRealizedLot struct {
	TradeDate       string
	AccountName     string
	Institution     string
	Symbol          string
	LotID           string
	Shares          string
	Acquired        string
	AcquisitionType string
	Term            string
	NetProceeds     string
	AllocatedBasis  string
	RealizedGain    string
}

type cpaHTMLRealizedLots struct {
	Annotation           string
	Lots                 []cpaHTMLRealizedLot
	ShortTermNetGain     string
	LongTermNetGain      string
	UnknownTermNetGain   string
	TotalNetProceeds     string
	TotalAllocatedBasis  string
	TotalNetRealizedGain string
}

type cpaHTMLDividend struct {
	Date            string
	AccountName     string
	Institution     string
	Symbol          string
	TaxCharacter    string
	Amount          string
	ReinvestedBasis string
}

type cpaHTMLInterest struct {
	Date        string
	AccountName string
	Institution string
	CreditID    string
	Amount      string
}

type cpaHTMLDividendsAndInterest struct {
	Dividends          []cpaHTMLDividend
	QualifiedDividends string
	OrdinaryDividends  string
	UnknownDividends   string
	TotalDividends     string
	Interest           []cpaHTMLInterest
	TotalInterest      string
}

type cpaHTMLRothConversion struct {
	Date             string
	FromAccountName  string
	FromAccountKind  string
	ToAccountName    string
	Amount           string
	VerificationNote string
}

type cpaHTML529Account struct {
	AccountName       string
	Institution       string
	Beneficiary       string
	OpenedOn          string
	AsOf              string
	Balance           string
	BalanceKnown      bool
	ContributionBasis string
}

type cpaHTML529Deposit struct {
	Date             string
	FlowID           string
	ToAccountName    string
	Amount           string
	VerificationNote string
}

type cpaHTML401kRoth struct {
	AccountName           string
	Institution           string
	Employer              string
	AsOf                  string
	Balance               string
	BalanceKnown          bool
	DesignatedRothBalance string
	DesignatedRothBasis   string
}

type cpaHTMLDecisionEvidence struct {
	EffectiveAt      string
	Title            string
	Category         string
	Status           string
	ReceiptID        string
	Summary          string
	VerificationNote string
}

type cpaHTMLTaxAdvantagedFlows struct {
	VerificationNotice   string
	RothConversions      []cpaHTMLRothConversion
	TotalRothConversions string
	Plan529Accounts      []cpaHTML529Account
	Plan529Deposits      []cpaHTML529Deposit
	Total529Deposits     string
	Plan401kRothAccounts []cpaHTML401kRoth
	EvidenceRecords      []cpaHTMLDecisionEvidence
}

type cpaHTMLHSAReceipt struct {
	ServiceDate        string
	HSAAccountID       string
	Provider           string
	Description        string
	Amount             string
	ReimbursedAmount   string
	ReimbursedOn       string
	UnreimbursedAmount string
}

type cpaHTMLHSAShoebox struct {
	Receipts                   []cpaHTMLHSAReceipt
	TaxYearReimbursed          string
	TaxYearIncurred            string
	CumulativeUnreimbursedAsOf string
}

type cpaHTMLEquityVest struct {
	VestDate    string
	Kind        string
	Symbol      string
	Owner       string
	Employer    string
	GrantID     string
	TrancheID   string
	Shares      string
	StrikePrice string
}

type cpaHTMLESPPPurchase struct {
	PurchaseDate  string
	Symbol        string
	Owner         string
	Employer      string
	GrantID       string
	Shares        string
	OfferingFMV   string
	PurchaseFMV   string
	PurchasePrice string
}

type cpaHTMLEquityComp struct {
	VestingTranches []cpaHTMLEquityVest
	ESPPPurchases   []cpaHTMLESPPPurchase
}

type cpaHTMLRealEstateProperty struct {
	Name                   string
	Kind                   string
	Owner                  string
	PurchaseDate           string
	PurchasePriceUSD       string
	ClosingCostsUSD        string
	CapitalImprovementsUSD string
	CostBasisAdjustmentUSD string
	AdjustedBasisUSD       string
	BasisAuditStatus       string
	PropertyTaxEscrowYTD   string
	PropertyTaxEscrowCount int
}

type cpaHTMLRealEstate struct {
	Properties                []cpaHTMLRealEstateProperty
	TotalPropertyTaxEscrowYTD string
}

type cpaHTMLPaycheckActual struct {
	WindowStart    string
	WindowEnd      string
	Title          string
	Summary        string
	EarnerID       string
	Metric         string
	ExpectedAmount string
	Status         string
	ReceiptID      string
}

type cpaHTMLPaycheckAndTax struct {
	PaycheckActuals []cpaHTMLPaycheckActual
	TaxDecisions    []cpaHTMLDecisionEvidence
}

type cpaHTMLTaxYearPrivateBusiness struct {
	AssetName              string
	AssetRef               string
	EntityForm             string
	Status                 string
	OrdinaryBusinessIncome string
	Distributions          string
	CapitalContinuityDelta string
}

type cpaHTMLTaxYearPosition struct {
	Completeness            string
	FilingStatus            string
	SafeHarborStatus        string
	SafeHarborBindingMethod string
	RequiredAnnualPayment   string
	FederalWithholdingTotal string
	FederalEstimatedTotal   string
	TotalFederalPayments    string
	SafeHarborShortfall     string
	SafeHarborSurplus       string
	NetShortTermAfterCarry  string
	NetLongTermAfterCarry   string
	PrivateBusinesses       []cpaHTMLTaxYearPrivateBusiness
	MissingInputs           []string
	UnsupportedBoundaries   []string
}

type cpaHTMLDocument struct {
	ID            string
	Kind          string
	Title         string
	TaxYear       int
	EffectiveDate string
	VerifiedAt    string
	SHA256        string
	URI           string
}

type cpaPacketHTMLDoc struct {
	TaxYear                     int
	AsOf                        string
	WindowStart                 string
	WindowEnd                   string
	PacketDigest                string
	Scope                       string
	AuthorizationBoundaryNotice string
	PolicyOmittedDomains        []string
	PolicyOmittedDomainsSummary string
	NonFabricationNotice        string
	Complete                    bool
	MissingInputs               []string
	ShowDocumentURI             bool
	DocumentURIColumnLabel      string
	RealizedLots                cpaHTMLRealizedLots
	DividendsAndInterest        cpaHTMLDividendsAndInterest
	TaxAdvantagedFlows          cpaHTMLTaxAdvantagedFlows
	HSAShoebox                  cpaHTMLHSAShoebox
	EquityComp                  cpaHTMLEquityComp
	RealEstate                  cpaHTMLRealEstate
	PaycheckAndTax              cpaHTMLPaycheckAndTax
	TaxYearPosition             *cpaHTMLTaxYearPosition
	Documents                   []cpaHTMLDocument
}

// RenderCPAPacketHTML renders a self-contained, CSP-hardened offline HTML CPA
// tax-year organizer from a projected planning.CPAPacket.
func RenderCPAPacketHTML(packet planning.CPAPacket) (string, error) {
	var buf bytes.Buffer
	if err := WriteCPAPacketHTML(&buf, packet); err != nil {
		return "", err
	}
	return buf.String(), nil
}

// WriteCPAPacketHTML writes the CSP-hardened offline HTML CPA organizer to w.
func WriteCPAPacketHTML(w io.Writer, packet planning.CPAPacket) error {
	doc := buildCPAPacketHTMLDoc(packet)
	return cpaPacketTemplate.Execute(w, doc)
}

func formatOptionalUSD(u *planning.USD) string {
	if u == nil {
		return "—"
	}
	return formatReviewUSD(*u)
}

func formatOptionalSignedUSD(u *planning.USD) string {
	if u == nil {
		return ""
	}
	return formatReviewSignedUSD(*u)
}

func formatOptionalUnitPrice(p *planning.UnitPrice) string {
	if p == nil {
		return "—"
	}
	return "$" + p.String()
}

func formatBalanceCell(b planning.Balance) (string, bool) {
	if v, ok := b.Value(); ok {
		return formatReviewUSD(v), true
	}
	return "Unavailable", false
}

func buildCPAPacketHTMLDoc(p planning.CPAPacket) cpaPacketHTMLDoc {
	showDocumentURI := false
	for _, d := range p.Documents {
		if d.URI != "" {
			showDocumentURI = true
			break
		}
	}
	docURIColumnLabel := "URI (full scope only)"
	if p.ScopeMeta.ViewScope == planning.ViewScopeCustom {
		docURIColumnLabel = "URI (policy-permitted)"
	}
	doc := cpaPacketHTMLDoc{
		TaxYear:                     p.TaxYear,
		AsOf:                        p.AsOf,
		WindowStart:                 p.WindowStart,
		WindowEnd:                   p.WindowEnd,
		PacketDigest:                p.PacketDigest,
		Scope:                       string(p.ScopeMeta.ViewScope),
		AuthorizationBoundaryNotice: p.ScopeMeta.AuthorizationBoundaryNotice,
		PolicyOmittedDomains:        p.ScopeMeta.PolicyOmittedDomains,
		PolicyOmittedDomainsSummary: strings.Join(p.ScopeMeta.PolicyOmittedDomains, ", "),
		NonFabricationNotice:        p.NonFabricationNotice,
		Complete:                    p.Complete,
		MissingInputs:               p.MissingInputs,
		ShowDocumentURI:             showDocumentURI,
		DocumentURIColumnLabel:      docURIColumnLabel,
		RealizedLots: cpaHTMLRealizedLots{
			Annotation:           p.RealizedLots.Annotation,
			ShortTermNetGain:     formatReviewSignedUSD(p.RealizedLots.ShortTermNetGain),
			LongTermNetGain:      formatReviewSignedUSD(p.RealizedLots.LongTermNetGain),
			UnknownTermNetGain:   formatOptionalSignedUSD(p.RealizedLots.UnknownTermNetGain),
			TotalNetProceeds:     formatReviewUSD(p.RealizedLots.TotalNetProceeds),
			TotalAllocatedBasis:  formatReviewUSD(p.RealizedLots.TotalAllocatedBasis),
			TotalNetRealizedGain: formatReviewSignedUSD(p.RealizedLots.TotalNetRealizedGain),
		},
		DividendsAndInterest: cpaHTMLDividendsAndInterest{
			QualifiedDividends: formatReviewUSD(p.DividendsAndInterest.QualifiedDividends),
			OrdinaryDividends:  formatReviewUSD(p.DividendsAndInterest.OrdinaryDividends),
			UnknownDividends:   formatReviewUSD(p.DividendsAndInterest.UnknownDividends),
			TotalDividends:     formatReviewUSD(p.DividendsAndInterest.TotalDividends),
			TotalInterest:      formatReviewUSD(p.DividendsAndInterest.TotalInterest),
		},
		TaxAdvantagedFlows: cpaHTMLTaxAdvantagedFlows{
			VerificationNotice:   p.TaxAdvantagedFlows.VerificationNotice,
			TotalRothConversions: formatReviewUSD(p.TaxAdvantagedFlows.TotalRothConversions),
			Total529Deposits:     formatReviewUSD(p.TaxAdvantagedFlows.Total529Deposits),
		},
		HSAShoebox: cpaHTMLHSAShoebox{
			TaxYearReimbursed:          formatReviewUSD(p.HSAShoebox.TaxYearReimbursed),
			TaxYearIncurred:            formatReviewUSD(p.HSAShoebox.TaxYearIncurred),
			CumulativeUnreimbursedAsOf: formatReviewUSD(p.HSAShoebox.CumulativeUnreimbursedAsOf),
		},
		RealEstate: cpaHTMLRealEstate{
			TotalPropertyTaxEscrowYTD: formatReviewUSD(p.RealEstate.TotalPropertyTaxEscrowYTD),
		},
	}

	for _, lot := range p.RealizedLots.Lots {
		doc.RealizedLots.Lots = append(doc.RealizedLots.Lots, cpaHTMLRealizedLot{
			TradeDate:       lot.TradeDate,
			AccountName:     lot.AccountName,
			Institution:     lot.Institution,
			Symbol:          lot.Symbol,
			LotID:           lot.LotID,
			Shares:          lot.Shares.String(),
			Acquired:        lot.Acquired,
			AcquisitionType: string(lot.AcquisitionType),
			Term:            lot.Term,
			NetProceeds:     formatReviewUSD(lot.NetProceeds),
			AllocatedBasis:  formatReviewUSD(lot.AllocatedBasis),
			RealizedGain:    formatReviewSignedUSD(lot.RealizedGain),
		})
	}

	for _, d := range p.DividendsAndInterest.Dividends {
		doc.DividendsAndInterest.Dividends = append(doc.DividendsAndInterest.Dividends, cpaHTMLDividend{
			Date:            d.Date,
			AccountName:     d.AccountName,
			Institution:     d.Institution,
			Symbol:          d.Symbol,
			TaxCharacter:    d.TaxCharacter,
			Amount:          formatReviewUSD(d.Amount),
			ReinvestedBasis: formatOptionalUSD(d.ReinvestedBasis),
		})
	}
	for _, intr := range p.DividendsAndInterest.Interest {
		doc.DividendsAndInterest.Interest = append(doc.DividendsAndInterest.Interest, cpaHTMLInterest{
			Date:        intr.Date,
			AccountName: intr.AccountName,
			Institution: intr.Institution,
			CreditID:    intr.CreditID,
			Amount:      formatReviewUSD(intr.Amount),
		})
	}

	for _, rc := range p.TaxAdvantagedFlows.RothConversions {
		doc.TaxAdvantagedFlows.RothConversions = append(doc.TaxAdvantagedFlows.RothConversions, cpaHTMLRothConversion{
			Date:             rc.Date,
			FromAccountName:  rc.FromAccountName,
			FromAccountKind:  rc.FromAccountKind,
			ToAccountName:    rc.ToAccountName,
			Amount:           formatReviewUSD(rc.Amount),
			VerificationNote: rc.VerificationNote,
		})
	}
	for _, acct := range p.TaxAdvantagedFlows.Plan529Accounts {
		balStr, known := formatBalanceCell(acct.Balance)
		doc.TaxAdvantagedFlows.Plan529Accounts = append(doc.TaxAdvantagedFlows.Plan529Accounts, cpaHTML529Account{
			AccountName:       acct.AccountName,
			Institution:       acct.Institution,
			Beneficiary:       acct.Beneficiary,
			OpenedOn:          acct.OpenedOn,
			AsOf:              acct.AsOf,
			Balance:           balStr,
			BalanceKnown:      known,
			ContributionBasis: formatOptionalUSD(acct.ContributionBasis),
		})
	}
	for _, dep := range p.TaxAdvantagedFlows.Plan529Deposits {
		doc.TaxAdvantagedFlows.Plan529Deposits = append(doc.TaxAdvantagedFlows.Plan529Deposits, cpaHTML529Deposit{
			Date:             dep.Date,
			FlowID:           dep.FlowID,
			ToAccountName:    dep.ToAccountName,
			Amount:           formatReviewUSD(dep.Amount),
			VerificationNote: dep.VerificationNote,
		})
	}
	for _, acct := range p.TaxAdvantagedFlows.Plan401kRothAccounts {
		balStr, known := formatBalanceCell(acct.Balance)
		doc.TaxAdvantagedFlows.Plan401kRothAccounts = append(doc.TaxAdvantagedFlows.Plan401kRothAccounts, cpaHTML401kRoth{
			AccountName:           acct.AccountName,
			Institution:           acct.Institution,
			Employer:              acct.Employer,
			AsOf:                  acct.AsOf,
			Balance:               balStr,
			BalanceKnown:          known,
			DesignatedRothBalance: formatOptionalUSD(acct.DesignatedRothBalance),
			DesignatedRothBasis:   formatOptionalUSD(acct.DesignatedRothBasis),
		})
	}
	for _, ev := range p.TaxAdvantagedFlows.EvidenceRecords {
		doc.TaxAdvantagedFlows.EvidenceRecords = append(doc.TaxAdvantagedFlows.EvidenceRecords, cpaHTMLDecisionEvidence{
			EffectiveAt:      ev.EffectiveAt,
			Title:            ev.Title,
			Category:         string(ev.Category),
			Status:           string(ev.Status),
			ReceiptID:        ev.ReceiptID,
			Summary:          ev.Summary,
			VerificationNote: ev.VerificationNote,
		})
	}

	for _, rec := range p.HSAShoebox.Receipts {
		doc.HSAShoebox.Receipts = append(doc.HSAShoebox.Receipts, cpaHTMLHSAReceipt{
			ServiceDate:        rec.ServiceDate,
			HSAAccountID:       rec.HSAAccountID,
			Provider:           rec.Provider,
			Description:        rec.Description,
			Amount:             formatReviewUSD(rec.Amount),
			ReimbursedAmount:   formatReviewUSD(rec.ReimbursedAmount),
			ReimbursedOn:       rec.ReimbursedOn,
			UnreimbursedAmount: formatReviewUSD(rec.UnreimbursedAmount),
		})
	}

	for _, tr := range p.EquityComp.VestingTranches {
		doc.EquityComp.VestingTranches = append(doc.EquityComp.VestingTranches, cpaHTMLEquityVest{
			VestDate:    tr.VestDate,
			Kind:        strings.ToUpper(tr.Kind),
			Symbol:      tr.Symbol,
			Owner:       tr.Owner,
			Employer:    tr.Employer,
			GrantID:     tr.GrantID,
			TrancheID:   tr.TrancheID,
			Shares:      tr.Shares.String(),
			StrikePrice: formatOptionalUnitPrice(tr.StrikePrice),
		})
	}
	for _, espp := range p.EquityComp.ESPPPurchases {
		doc.EquityComp.ESPPPurchases = append(doc.EquityComp.ESPPPurchases, cpaHTMLESPPPurchase{
			PurchaseDate:  espp.PurchaseDate,
			Symbol:        espp.Symbol,
			Owner:         espp.Owner,
			Employer:      espp.Employer,
			GrantID:       espp.GrantID,
			Shares:        espp.Shares.String(),
			OfferingFMV:   formatOptionalUnitPrice(espp.OfferingFMV),
			PurchaseFMV:   formatOptionalUnitPrice(espp.PurchaseFMV),
			PurchasePrice: formatOptionalUnitPrice(espp.PurchasePrice),
		})
	}

	for _, prop := range p.RealEstate.Properties {
		doc.RealEstate.Properties = append(doc.RealEstate.Properties, cpaHTMLRealEstateProperty{
			Name:                   prop.Name,
			Kind:                   prop.Kind,
			Owner:                  prop.Owner,
			PurchaseDate:           prop.PurchaseDate,
			PurchasePriceUSD:       formatReviewUSD(prop.PurchasePriceUSD),
			ClosingCostsUSD:        formatReviewUSD(prop.ClosingCostsUSD),
			CapitalImprovementsUSD: formatReviewUSD(prop.CapitalImprovementsUSD),
			CostBasisAdjustmentUSD: formatOptionalUSD(prop.CostBasisAdjustmentUSD),
			AdjustedBasisUSD:       formatReviewUSD(prop.AdjustedBasisUSD),
			BasisAuditStatus:       string(prop.BasisAuditStatus),
			PropertyTaxEscrowYTD:   formatReviewUSD(prop.PropertyTaxEscrowYTD),
			PropertyTaxEscrowCount: prop.PropertyTaxEscrowCount,
		})
	}

	for _, pa := range p.PaycheckAndTax.PaycheckActuals {
		doc.PaycheckAndTax.PaycheckActuals = append(doc.PaycheckAndTax.PaycheckActuals, cpaHTMLPaycheckActual{
			WindowStart:    pa.WindowStart,
			WindowEnd:      pa.WindowEnd,
			Title:          pa.Title,
			Summary:        pa.Summary,
			EarnerID:       pa.EarnerID,
			Metric:         pa.Metric,
			ExpectedAmount: formatReviewUSD(pa.ExpectedAmount),
			Status:         string(pa.Status),
			ReceiptID:      pa.ReceiptID,
		})
	}
	for _, td := range p.PaycheckAndTax.TaxDecisions {
		doc.PaycheckAndTax.TaxDecisions = append(doc.PaycheckAndTax.TaxDecisions, cpaHTMLDecisionEvidence{
			EffectiveAt:      td.EffectiveAt,
			Title:            td.Title,
			Category:         string(td.Category),
			Status:           string(td.Status),
			ReceiptID:        td.ReceiptID,
			Summary:          td.Summary,
			VerificationNote: td.VerificationNote,
		})
	}

	if p.TaxYearPosition != nil {
		typ := p.TaxYearPosition
		annualTarget := typ.SafeHarbor.RequiredAnnualPayment
		if annualTarget == nil {
			annualTarget = typ.SafeHarbor.PriorYearTarget
		}
		sec := &cpaHTMLTaxYearPosition{
			Completeness:            typ.Completeness,
			FilingStatus:            typ.FilingStatus,
			SafeHarborStatus:        typ.SafeHarbor.Status,
			SafeHarborBindingMethod: typ.SafeHarbor.BindingMethod,
			RequiredAnnualPayment:   formatOptionalUSD(annualTarget),
			FederalWithholdingTotal: formatReviewUSD(typ.Payments.FederalWithholdingTotal),
			FederalEstimatedTotal:   formatReviewUSD(typ.Payments.FederalEstimatedTotal),
			TotalFederalPayments:    formatReviewUSD(typ.Payments.TotalFederalPayments),
			SafeHarborShortfall:     formatOptionalUSD(typ.SafeHarbor.SafeHarborShortfall),
			SafeHarborSurplus:       formatOptionalUSD(typ.SafeHarbor.SafeHarborSurplus),
			NetShortTermAfterCarry:  formatOptionalSignedUSD(typ.CapitalGains.NetShortTermAfterCarryforward),
			NetLongTermAfterCarry:   formatOptionalSignedUSD(typ.CapitalGains.NetLongTermAfterCarryforward),
			MissingInputs:           typ.MissingInputs,
			UnsupportedBoundaries:   typ.UnsupportedBoundaries,
		}
		for _, pb := range typ.PrivateBusinesses.Assets {
			ordBiz := "—"
			dists := "—"
			if pb.Items != nil {
				ordBiz = formatReviewSignedUSD(pb.Items.OrdinaryBusinessIncome)
				dists = formatReviewUSD(pb.Items.Distributions)
			}
			delta := "—"
			if pb.CapitalContinuityDelta != nil {
				delta = formatReviewSignedUSD(*pb.CapitalContinuityDelta)
			}
			sec.PrivateBusinesses = append(sec.PrivateBusinesses, cpaHTMLTaxYearPrivateBusiness{
				AssetName:              pb.AssetName,
				AssetRef:               pb.AssetRef.String(),
				EntityForm:             pb.EntityForm,
				Status:                 pb.Status,
				OrdinaryBusinessIncome: ordBiz,
				Distributions:          dists,
				CapitalContinuityDelta: delta,
			})
		}
		doc.TaxYearPosition = sec
	}

	for _, d := range p.Documents {
		doc.Documents = append(doc.Documents, cpaHTMLDocument{
			ID:            d.ID,
			Kind:          string(d.Kind),
			Title:         d.Title,
			TaxYear:       d.TaxYear,
			EffectiveDate: d.EffectiveDate,
			VerifiedAt:    d.VerifiedAt,
			SHA256:        d.SHA256,
			URI:           d.URI,
		})
	}

	return doc
}
