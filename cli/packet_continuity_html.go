package cli

import (
	"bytes"
	"io"

	"github.com/KameronKales/planfi-cli/internal/packethtml"
	"github.com/KameronKales/planfi-cli/planning"
)

// RenderContinuityPacketHTML renders packet into w as a self-contained,
// CSP-hardened offline HTML5 Continuity ("Hit-by-a-Bus") binder with zero
// scripts, zero external resources, and plain HTML-escaped <code> portalUrls.
func RenderContinuityPacketHTML(w io.Writer, packet planning.ContinuityPacket, engineVersion string) error {
	return packethtml.RenderContinuity(w, packet, engineVersion)
}

func renderContinuityPacketHTMLString(packet planning.ContinuityPacket, engineVersion string) (string, error) {
	var buf bytes.Buffer
	if err := RenderContinuityPacketHTML(&buf, packet, engineVersion); err != nil {
		return "", err
	}
	return buf.String(), nil
}
