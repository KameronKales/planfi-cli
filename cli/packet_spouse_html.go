package cli

import (
	"io"

	"github.com/KameronKales/planfi-cli/internal/packethtml"
	"github.com/KameronKales/planfi-cli/planning"
)

const spousePrintMaxHoldingRows = packethtml.SpousePrintMaxHoldingRows

// RenderSpousePacketHTML renders a self-contained, CSP-hardened offline HTML
// 1-page Spouse Executive Briefing packet. All dynamic strings are strictly
// auto-escaped by html/template with zero inline scripts and zero external
// resources.
func RenderSpousePacketHTML(w io.Writer, packet planning.SpousePacket) error {
	return packethtml.RenderSpouse(w, packet, "")
}

func buildSpousePacketHTMLDoc(packet planning.SpousePacket) packethtml.SpouseDoc {
	return packethtml.BuildSpouseDoc(packet, "")
}
