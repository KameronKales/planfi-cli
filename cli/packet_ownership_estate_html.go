package cli

import (
	_ "embed"
	"fmt"
	"html/template"
	"io"
	"strings"

	"github.com/KameronKales/planfi-cli/planning"
)

//go:embed packet_assets/ownership.html
var ownershipPacketDocument string

//go:embed packet_assets/estate.html
var estatePacketDocument string

var (
	ownershipPacketTemplate = template.Must(template.New("ownership-packet").Parse(ownershipPacketDocument))
	estatePacketTemplate    = template.Must(template.New("estate-packet").Parse(estatePacketDocument))
)

type packetInstrumentHTMLRow struct {
	ID              string
	Kind            string
	SubjectsDisplay string
	Appointments    []planning.PacketAppointmentRow
}

type packetAssetTitlingHTMLRow struct {
	AssetRef          string
	AssetLabel        string
	HasValuation      bool
	Valuation         reviewDigestBalance
	CurrentTitling    string
	TargetTitling     string
	FundingStatus     string
	FundingBadgeClass string
	Owners            []planning.PacketShareRow
	TransferEvidence  string
	VerifiedAsOf      string
	FindingCodes      []string
}

type packetBeneficiaryHTMLRow struct {
	AssetRef   string
	AssetLabel string
	Source     string
	Primary    []planning.PacketShareRow
	Contingent []planning.PacketShareRow
}

type packetAuditFindingHTMLRow struct {
	Ref        string
	Code       string
	Path       string
	BadgeClass string
}

type packetDocumentHTMLRow struct {
	ID                string
	Kind              string
	POAType           string
	Title             string
	Status            string
	StatusClass       string
	EffectiveDate     string
	ExpiresOn         string
	VerifiedAt        string
	SHA256Short       string
	LinkedRefsDisplay string
	URI               string
}

type packetPropertyDeedHTMLRow struct {
	PropertyRef       string
	Name              string
	Kind              string
	PurchaseDate      string
	Valuation         reviewDigestBalance
	HasOwnershipEdge  bool
	CurrentTitling    string
	TargetTitling     string
	FundingStatus     string
	FundingBadgeClass string
	TransferEvidence  string
	VerifiedAsOf      string
	DeedDocuments     []packetDocumentHTMLRow
}

type packetInsuranceHTMLRow struct {
	PolicyRef               string
	Kind                    string
	Carrier                 string
	PolicyNumber            string
	EmployerSponsored       bool
	OwnerEntityName         string
	InsuredEntityName       string
	LinkedAssetRef          string
	CoverageAmount          string
	Deductible              string
	AnnualPremium           string
	RenewalDate             string
	TermEndDate             string
	Status                  string
	StatusClass             string
	PrimaryBeneficiaries    []planning.PacketShareRow
	ContingentBeneficiaries []planning.PacketShareRow
}

type packetAdvisorHTMLRow struct {
	ID                string
	Name              string
	Firm              string
	Email             string
	Phone             string
	Notes             string
	LinkedRefsDisplay string
}

type ownershipPacketHTMLDoc struct {
	AsOf                        string
	ViewScope                   string
	PolicyOmittedDomains        []string
	AuthorizationBoundaryNotice string
	GraphDigestShort            string
	NodeCount                   int
	EdgeCount                   int
	HealthFlagCount             int
	Complete                    bool
	MissingInputs               []string
	AuditStatusLabel            string
	AuditBadgeClass             string
	AssetsReviewed              int
	GraphSVG                    template.HTML
	Entities                    []planning.PacketEntityRow
	EstateInstruments           []packetInstrumentHTMLRow
	AssetTitling                []packetAssetTitlingHTMLRow
	Beneficiaries               []packetBeneficiaryHTMLRow
	AuditFindings               []packetAuditFindingHTMLRow
}

type estatePacketHTMLDoc struct {
	AsOf                        string
	ViewScope                   string
	PolicyOmittedDomains        []string
	AuthorizationBoundaryNotice string
	GraphDigestShort            string
	Complete                    bool
	MissingInputs               []string
	AuditStatusLabel            string
	AuditBadgeClass             string
	AssetsReviewed              int
	GraphSVG                    template.HTML
	TrustFundingAudit           []packetAssetTitlingHTMLRow
	AuditFindings               []packetAuditFindingHTMLRow
	EstateInstruments           []packetInstrumentHTMLRow
	PropertyDeeds               []packetPropertyDeedHTMLRow
	InsurancePolicies           []packetInsuranceHTMLRow
	ShowPolicyNumber            bool
	DocumentChecklist           []packetDocumentHTMLRow
	ShowDocumentURI             bool
	AdvisorContacts             []packetAdvisorHTMLRow
	ShowAdvisorNotes            bool
}

// RenderOwnershipPacketHTML renders a self-contained, CSP-hardened offline
// HTML Ownership Topology packet. The embedded <svg> is always generated
// directly via planning.RenderHouseholdGraphSVG(packet.Graph) before being
// wrapped in template.HTML so untrusted markup can never bypass escaping.
func RenderOwnershipPacketHTML(w io.Writer, packet planning.OwnershipPacket) error {
	svg, err := planning.RenderHouseholdGraphSVG(packet.Graph)
	if err != nil {
		return err
	}
	doc := buildOwnershipPacketHTMLDoc(packet, svg)
	return ownershipPacketTemplate.Execute(w, doc)
}

// RenderEstatePacketHTML renders a self-contained, CSP-hardened offline HTML
// Estate Planning & Trust-Funding packet. The embedded <svg> is always
// generated directly via planning.RenderHouseholdGraphSVG(packet.Graph) before
// being wrapped in template.HTML so untrusted markup can never bypass escaping.
func RenderEstatePacketHTML(w io.Writer, packet planning.EstatePacket) error {
	svg, err := planning.RenderHouseholdGraphSVG(packet.Graph)
	if err != nil {
		return err
	}
	doc := buildEstatePacketHTMLDoc(packet, svg)
	return estatePacketTemplate.Execute(w, doc)
}

func buildOwnershipPacketHTMLDoc(packet planning.OwnershipPacket, trustedSVG string) ownershipPacketHTMLDoc {
	auditLabel, auditClass := packetAuditStatusBadge(packet.OwnershipAudit)
	return ownershipPacketHTMLDoc{
		AsOf:                        packet.AsOf,
		ViewScope:                   string(packet.ScopeMeta.ViewScope),
		PolicyOmittedDomains:        packet.ScopeMeta.PolicyOmittedDomains,
		AuthorizationBoundaryNotice: packet.ScopeMeta.AuthorizationBoundaryNotice,
		GraphDigestShort:            shortPacketHex(packet.Graph.GraphDigest),
		NodeCount:                   packet.Graph.Summary.NodeCount,
		EdgeCount:                   packet.Graph.Summary.EdgeCount,
		HealthFlagCount:             packet.Graph.Summary.HealthFlagCount,
		Complete:                    packet.Completeness.Complete,
		MissingInputs:               packet.Completeness.MissingInputs,
		AuditStatusLabel:            auditLabel,
		AuditBadgeClass:             auditClass,
		AssetsReviewed:              packet.OwnershipAudit.AssetsReviewed,
		GraphSVG:                    template.HTML(trustedSVG),
		Entities:                    packet.Entities,
		EstateInstruments:           mapPacketInstrumentsHTML(packet.EstateInstruments),
		AssetTitling:                mapPacketAssetTitlingHTML(packet.AssetTitling),
		Beneficiaries:               mapPacketBeneficiariesHTML(packet.Beneficiaries),
		AuditFindings:               mapPacketAuditFindingsHTML(packet.OwnershipAudit.Findings),
	}
}

func buildEstatePacketHTMLDoc(packet planning.EstatePacket, trustedSVG string) estatePacketHTMLDoc {
	auditLabel, auditClass := packetAuditStatusBadge(packet.OwnershipAudit)
	policies, showPolicyNumber := mapPacketInsuranceHTML(packet.InsurancePolicies)
	docs, showURI := mapPacketDocumentsHTML(packet.DocumentChecklist)
	contacts, showNotes := mapPacketAdvisorsHTML(packet.AdvisorContacts)

	return estatePacketHTMLDoc{
		AsOf:                        packet.AsOf,
		ViewScope:                   string(packet.ScopeMeta.ViewScope),
		PolicyOmittedDomains:        packet.ScopeMeta.PolicyOmittedDomains,
		AuthorizationBoundaryNotice: packet.ScopeMeta.AuthorizationBoundaryNotice,
		GraphDigestShort:            shortPacketHex(packet.Graph.GraphDigest),
		Complete:                    packet.Completeness.Complete,
		MissingInputs:               packet.Completeness.MissingInputs,
		AuditStatusLabel:            auditLabel,
		AuditBadgeClass:             auditClass,
		AssetsReviewed:              packet.OwnershipAudit.AssetsReviewed,
		GraphSVG:                    template.HTML(trustedSVG),
		TrustFundingAudit:           mapPacketAssetTitlingHTML(packet.TrustFundingAudit),
		AuditFindings:               mapPacketAuditFindingsHTML(packet.OwnershipAudit.Findings),
		EstateInstruments:           mapPacketInstrumentsHTML(packet.EstateInstruments),
		PropertyDeeds:               mapPacketPropertyDeedsHTML(packet.PropertyDeeds),
		InsurancePolicies:           policies,
		ShowPolicyNumber:            showPolicyNumber,
		DocumentChecklist:           docs,
		ShowDocumentURI:             showURI,
		AdvisorContacts:             contacts,
		ShowAdvisorNotes:            showNotes,
	}
}

func mapPacketInstrumentsHTML(rows []planning.PacketInstrumentRow) []packetInstrumentHTMLRow {
	out := make([]packetInstrumentHTMLRow, 0, len(rows))
	for _, r := range rows {
		parts := make([]string, 0, len(r.SubjectRefs))
		for i, ref := range r.SubjectRefs {
			name := string(ref)
			if i < len(r.SubjectNames) && r.SubjectNames[i] != "" {
				name = r.SubjectNames[i]
			}
			parts = append(parts, fmt.Sprintf("%s (%s)", name, ref))
		}
		out = append(out, packetInstrumentHTMLRow{
			ID:              r.ID,
			Kind:            string(r.Kind),
			SubjectsDisplay: strings.Join(parts, ", "),
			Appointments:    r.Appointments,
		})
	}
	return out
}

func mapPacketAssetTitlingHTML(rows []planning.PacketAssetTitlingRow) []packetAssetTitlingHTMLRow {
	out := make([]packetAssetTitlingHTMLRow, 0, len(rows))
	for _, r := range rows {
		codes := make([]string, 0, len(r.FindingCodes))
		for _, c := range r.FindingCodes {
			codes = append(codes, string(c))
		}
		item := packetAssetTitlingHTMLRow{
			AssetRef:          string(r.AssetRef),
			AssetLabel:        r.AssetLabel,
			CurrentTitling:    formatPacketTitlingSummary(r.CurrentTitling),
			TargetTitling:     formatPacketTitlingSummary(r.TargetTitling),
			FundingStatus:     string(r.FundingStatus),
			FundingBadgeClass: packetFundingBadgeClass(r.FundingStatus),
			Owners:            r.Owners,
			TransferEvidence:  string(r.TransferEvidence),
			VerifiedAsOf:      r.VerifiedAsOf,
			FindingCodes:      codes,
		}
		if r.Valuation != nil {
			item.HasValuation = true
			item.Valuation = formatReviewBalance(*r.Valuation, "")
		}
		out = append(out, item)
	}
	return out
}

func mapPacketBeneficiariesHTML(rows []planning.PacketBeneficiaryRow) []packetBeneficiaryHTMLRow {
	out := make([]packetBeneficiaryHTMLRow, 0, len(rows))
	for _, r := range rows {
		out = append(out, packetBeneficiaryHTMLRow{
			AssetRef:   string(r.AssetRef),
			AssetLabel: r.AssetLabel,
			Source:     r.Source,
			Primary:    r.Primary,
			Contingent: r.Contingent,
		})
	}
	return out
}

func mapPacketAuditFindingsHTML(findings []planning.OwnershipAuditFinding) []packetAuditFindingHTMLRow {
	out := make([]packetAuditFindingHTMLRow, 0, len(findings))
	for _, f := range findings {
		out = append(out, packetAuditFindingHTMLRow{
			Ref:        string(f.Ref),
			Code:       string(f.Code),
			Path:       f.Path,
			BadgeClass: packetAuditFindingBadgeClass(f.Code),
		})
	}
	return out
}

func mapPacketPropertyDeedsHTML(rows []planning.PacketPropertyDeedRow) []packetPropertyDeedHTMLRow {
	out := make([]packetPropertyDeedHTMLRow, 0, len(rows))
	for _, r := range rows {
		cur := "—"
		tgt := "—"
		if r.CurrentTitling != nil {
			cur = formatPacketTitlingSummary(*r.CurrentTitling)
		}
		if r.TargetTitling != nil {
			tgt = formatPacketTitlingSummary(*r.TargetTitling)
		}
		deeds, _ := mapPacketDocumentsHTML(r.DeedDocuments)
		out = append(out, packetPropertyDeedHTMLRow{
			PropertyRef:       string(r.PropertyRef),
			Name:              r.Name,
			Kind:              r.Kind,
			PurchaseDate:      r.PurchaseDate,
			Valuation:         formatReviewBalance(r.Valuation, ""),
			HasOwnershipEdge:  r.HasOwnershipEdge,
			CurrentTitling:    cur,
			TargetTitling:     tgt,
			FundingStatus:     string(r.FundingStatus),
			FundingBadgeClass: packetFundingBadgeClass(r.FundingStatus),
			TransferEvidence:  string(r.TransferEvidence),
			VerifiedAsOf:      r.VerifiedAsOf,
			DeedDocuments:     deeds,
		})
	}
	return out
}

func mapPacketInsuranceHTML(rows []planning.PacketInsuranceRow) ([]packetInsuranceHTMLRow, bool) {
	out := make([]packetInsuranceHTMLRow, 0, len(rows))
	showPolicyNumber := false
	for _, r := range rows {
		if r.PolicyNumber != "" {
			showPolicyNumber = true
		}
		statusClass := "badge-ok"
		if r.Status == "expired" {
			statusClass = "badge-danger"
		}
		out = append(out, packetInsuranceHTMLRow{
			PolicyRef:               string(r.PolicyRef),
			Kind:                    string(r.Kind),
			Carrier:                 r.Carrier,
			PolicyNumber:            r.PolicyNumber,
			EmployerSponsored:       r.EmployerSponsored,
			OwnerEntityName:         r.OwnerEntityName,
			InsuredEntityName:       r.InsuredEntityName,
			LinkedAssetRef:          r.LinkedAssetRef,
			CoverageAmount:          formatReviewUSD(r.CoverageAmount),
			Deductible:              formatReviewUSD(r.Deductible),
			AnnualPremium:           formatReviewUSD(r.AnnualPremium),
			RenewalDate:             r.RenewalDate,
			TermEndDate:             r.TermEndDate,
			Status:                  r.Status,
			StatusClass:             statusClass,
			PrimaryBeneficiaries:    r.PrimaryBeneficiaries,
			ContingentBeneficiaries: r.ContingentBeneficiaries,
		})
	}
	return out, showPolicyNumber
}

func mapPacketDocumentsHTML(rows []planning.PacketDocumentRow) ([]packetDocumentHTMLRow, bool) {
	out := make([]packetDocumentHTMLRow, 0, len(rows))
	showURI := false
	for _, r := range rows {
		if r.Document.URI != "" {
			showURI = true
		}
		linked := make([]string, 0, len(r.Document.LinkedRefs))
		for _, ref := range r.Document.LinkedRefs {
			linked = append(linked, string(ref))
		}
		out = append(out, packetDocumentHTMLRow{
			ID:                r.Document.ID,
			Kind:              string(r.Document.Kind),
			POAType:           string(r.Document.POAType),
			Title:             r.Document.Title,
			Status:            r.Status,
			StatusClass:       packetDocStatusBadgeClass(r.Status),
			EffectiveDate:     r.Document.EffectiveDate,
			ExpiresOn:         r.Document.ExpiresOn,
			VerifiedAt:        r.Document.VerifiedAt,
			SHA256Short:       shortPacketHex(r.Document.SHA256),
			LinkedRefsDisplay: strings.Join(linked, ", "),
			URI:               r.Document.URI,
		})
	}
	return out, showURI
}

func mapPacketAdvisorsHTML(rows []planning.ProjectedAdvisorContact) ([]packetAdvisorHTMLRow, bool) {
	out := make([]packetAdvisorHTMLRow, 0, len(rows))
	showNotes := false
	for _, r := range rows {
		if r.Notes != "" {
			showNotes = true
		}
		linked := make([]string, 0, len(r.LinkedRefs))
		for _, ref := range r.LinkedRefs {
			linked = append(linked, string(ref))
		}
		out = append(out, packetAdvisorHTMLRow{
			ID:                r.ID,
			Name:              r.Name,
			Firm:              r.Firm,
			Email:             r.Email,
			Phone:             r.Phone,
			Notes:             r.Notes,
			LinkedRefsDisplay: strings.Join(linked, ", "),
		})
	}
	return out, showNotes
}

func formatPacketTitlingSummary(s planning.PacketTitlingSummary) string {
	holders := s.HolderNames
	if len(holders) == 0 {
		holders = make([]string, 0, len(s.HolderRefs))
		for _, ref := range s.HolderRefs {
			holders = append(holders, string(ref))
		}
	}
	out := fmt.Sprintf("%s: %s", s.Kind, strings.Join(holders, ", "))
	if s.CustodianName != "" {
		out += fmt.Sprintf(" (custodian: %s)", s.CustodianName)
	} else if s.CustodianRef != "" {
		out += fmt.Sprintf(" (custodian: %s)", s.CustodianRef)
	}
	return out
}

func packetFundingBadgeClass(status planning.OwnershipFundingStatus) string {
	switch status {
	case planning.OwnershipFundingFunded:
		return "badge-ok"
	case planning.OwnershipFundingPending:
		return "badge-warn"
	case planning.OwnershipFundingIntentionallyOutside:
		return "badge-info"
	default:
		return "badge-muted"
	}
}

func packetAuditStatusBadge(audit planning.OwnershipAuditResult) (string, string) {
	if audit.AssetsReviewed == 0 {
		return "No Assets", "badge-muted"
	}
	if audit.Complete && len(audit.Findings) == 0 {
		return "Complete", "badge-ok"
	}
	if audit.Complete {
		return "Action Needed", "badge-warn"
	}
	return "Incomplete", "badge-danger"
}

func packetAuditFindingBadgeClass(code planning.OwnershipAuditFindingCode) string {
	switch code {
	case planning.OwnershipFindingMissingEdge,
		planning.OwnershipFindingUnresolvedAsset,
		planning.OwnershipFindingPendingTrustRetitling,
		planning.OwnershipFindingMissingPrimary:
		return "badge-danger"
	case planning.OwnershipFindingIndividualRecorded:
		return "badge-info"
	default:
		return "badge-warn"
	}
}

func packetDocStatusBadgeClass(status string) string {
	switch status {
	case "current":
		return "badge-ok"
	case "expired":
		return "badge-danger"
	default:
		return "badge-warn"
	}
}

func shortPacketHex(hexStr string) string {
	if len(hexStr) > 16 {
		return hexStr[:16]
	}
	if hexStr == "" {
		return "—"
	}
	return hexStr
}
