package planning

import (
	"fmt"
	"html"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
)

const (
	svgFontFamily = "system-ui,-apple-system,Segoe UI,Roboto,sans-serif"

	svgPaddingX           = 24
	svgPaddingTop         = 20
	svgPaddingBottom      = 20
	svgHeaderHeight       = 56
	svgColumnHeaderHeight = 30
	svgColumnWidth        = 252
	svgColumnGap          = 112
	svgNodeHeight         = 72
	svgNodeGapY           = 20
	svgLegendGapTop       = 28
	svgLegendHeight       = 52

	svgEmptyWidth  = 640
	svgEmptyHeight = 200

	svgTotalWidth = 2*svgPaddingX + 4*svgColumnWidth + 3*svgColumnGap
)

var svgColumnTitles = [4]string{
	"Entities",
	"Estate Instruments",
	"Assets, Policies & Liabilities",
	"Documents & Contacts",
}

type svgNodeBox struct {
	node   GraphNode
	column int
	row    int
	x      int
	y      int
	width  int
	height int
}

type svgEdgeStyle struct {
	className     string
	stroke        string
	strokeWidth   int
	dashArray     string
	lineCap       string
	markerID      string
	labelFill     string
	labelBorder   string
	fundingStatus string
}

type svgPlacedEdge struct {
	edge         GraphEdge
	style        svgEdgeStyle
	pathD        string
	label        string
	labelX       int
	labelY       int
	tooltipTitle string
}

type svgFlagCounts struct {
	action   int
	warning  int
	info     int
	messages []string
}

// RenderHouseholdGraphSVG converts a HouseholdGraphResult into a standalone,
// deterministic, byte-identical, XML-escaped, zero-script pure-Go UTF-8 SVG
// diagram (HouseholdGraphSVG/v1) using exact integer-pixel coordinates in a
// fixed 4-column layered layout.
func RenderHouseholdGraphSVG(graph HouseholdGraphResult) (string, error) {
	if graph.SchemaVersion != 0 && graph.SchemaVersion != HouseholdGraphSchemaVersion {
		return "", contractjson.At("schemaVersion", fmt.Errorf("schemaVersion must be %d", HouseholdGraphSchemaVersion))
	}
	if graph.ScopeMeta.ViewScope == ViewScopeCustom {
		if !isLowerHexSHA256(graph.ScopeMeta.PolicyDigest) {
			return "", contractjson.At("scopeMeta", contractjson.At("policyDigest", fmt.Errorf("policyDigest must be a 64-character lowercase hex SHA-256 digest when viewScope is custom")))
		}
	} else if graph.ScopeMeta.ViewScope != "" {
		if !graph.ScopeMeta.ViewScope.IsValid() {
			return "", contractjson.At("scopeMeta", contractjson.At("viewScope", fmt.Errorf("unknown view scope %q", graph.ScopeMeta.ViewScope)))
		}
		if graph.ScopeMeta.PolicyDigest != "" {
			return "", contractjson.At("scopeMeta", contractjson.At("policyDigest", fmt.Errorf("policyDigest must be omitted for preset viewScope")))
		}
	}

	nodeIDs := make(map[string]struct{}, len(graph.Nodes))
	for i, node := range graph.Nodes {
		idx := strconv.Itoa(i)
		if !node.Kind.IsValid() {
			return "", contractjson.At("nodes", contractjson.At(idx, contractjson.At("kind", fmt.Errorf("unknown graph node kind %q", node.Kind))))
		}
		if node.ID == "" {
			return "", contractjson.At("nodes", contractjson.At(idx, contractjson.At("id", fmt.Errorf("node id must be nonempty"))))
		}
		if _, dup := nodeIDs[node.ID]; dup {
			return "", contractjson.At("nodes", contractjson.At(idx, contractjson.At("id", fmt.Errorf("duplicate node id %q", node.ID))))
		}
		nodeIDs[node.ID] = struct{}{}
	}

	for i, edge := range graph.Edges {
		idx := strconv.Itoa(i)
		if !edge.Kind.IsValid() {
			return "", contractjson.At("edges", contractjson.At(idx, contractjson.At("kind", fmt.Errorf("unknown graph edge kind %q", edge.Kind))))
		}
		if _, ok := nodeIDs[edge.FromNodeID]; !ok {
			return "", contractjson.At("edges", contractjson.At(idx, contractjson.At("fromNodeId", fmt.Errorf("edge references missing node %q", edge.FromNodeID))))
		}
		if _, ok := nodeIDs[edge.ToNodeID]; !ok {
			return "", contractjson.At("edges", contractjson.At(idx, contractjson.At("toNodeId", fmt.Errorf("edge references missing node %q", edge.ToNodeID))))
		}
		if edge.Bps != nil && (*edge.Bps < MinOwnershipShareBps || *edge.Bps > MaxOwnershipBps) {
			return "", contractjson.At("edges", contractjson.At(idx, contractjson.At("bps", fmt.Errorf("bps must be between %d and %d", MinOwnershipShareBps, MaxOwnershipBps))))
		}
	}

	for i, flag := range graph.HealthFlags {
		idx := strconv.Itoa(i)
		if flag.Severity != "" && !flag.Severity.IsValid() {
			return "", contractjson.At("healthFlags", contractjson.At(idx, contractjson.At("severity", fmt.Errorf("unknown severity %q", flag.Severity))))
		}
		if flag.Category != "" && !flag.Category.IsValid() {
			return "", contractjson.At("healthFlags", contractjson.At(idx, contractjson.At("category", fmt.Errorf("unknown category %q", flag.Category))))
		}
		if flag.NodeID != "" {
			if _, ok := nodeIDs[flag.NodeID]; !ok {
				return "", contractjson.At("healthFlags", contractjson.At(idx, contractjson.At("nodeId", fmt.Errorf("health flag references missing node %q", flag.NodeID))))
			}
		}
	}

	flags := canonicalizeGraphHealthFlags(graph.HealthFlags)
	if len(graph.Nodes) == 0 {
		return renderEmptyHouseholdGraphSVG(graph, len(flags)), nil
	}

	// Canonically sort defensive copies so layout and output are strictly
	// insertion-order invariant and byte-identical across repeated calls.
	nodes := slices.Clone(graph.Nodes)
	slices.SortFunc(nodes, compareGraphNode)
	edges := canonicalizeGraphEdges(graph.Edges)

	var colNodes [4][]GraphNode
	for _, node := range nodes {
		col := graphNodeColumn(node.Kind)
		colNodes[col] = append(colNodes[col], node)
	}

	maxRows := 1
	for c := 0; c < 4; c++ {
		if len(colNodes[c]) > maxRows {
			maxRows = len(colNodes[c])
		}
	}

	bodyTop := svgPaddingTop + svgHeaderHeight + svgColumnHeaderHeight
	bodyHeight := maxRows*svgNodeHeight + (maxRows-1)*svgNodeGapY
	legendY := bodyTop + bodyHeight + svgLegendGapTop
	totalHeight := legendY + svgLegendHeight + svgPaddingBottom

	boxes := make(map[string]svgNodeBox, len(nodes))
	orderedBoxes := make([]svgNodeBox, 0, len(nodes))
	for c := 0; c < 4; c++ {
		x := svgColumnX(c)
		for row, node := range colNodes[c] {
			y := bodyTop + row*(svgNodeHeight+svgNodeGapY)
			box := svgNodeBox{
				node:   node,
				column: c,
				row:    row,
				x:      x,
				y:      y,
				width:  svgColumnWidth,
				height: svgNodeHeight,
			}
			boxes[node.ID] = box
			orderedBoxes = append(orderedBoxes, box)
		}
	}

	flagsByNode := make(map[string]*svgFlagCounts)
	var actionTotal, warningTotal, infoTotal int
	for _, flag := range flags {
		switch flag.Severity {
		case GraphFlagSeverityAction:
			actionTotal++
		case GraphFlagSeverityWarning:
			warningTotal++
		case GraphFlagSeverityInfo:
			infoTotal++
		}
		if flag.NodeID == "" {
			continue
		}
		fc := flagsByNode[flag.NodeID]
		if fc == nil {
			fc = &svgFlagCounts{}
			flagsByNode[flag.NodeID] = fc
		}
		switch flag.Severity {
		case GraphFlagSeverityAction:
			fc.action++
		case GraphFlagSeverityWarning:
			fc.warning++
		case GraphFlagSeverityInfo:
			fc.info++
		}
		if flag.Message != "" {
			fc.messages = append(fc.messages, fmt.Sprintf("[%s] %s", flag.Severity, flag.Message))
		}
	}

	// Precompute deterministic per-node port counts so parallel edges separate cleanly.
	outTotal := make(map[string]int, len(nodes))
	inTotal := make(map[string]int, len(nodes))
	for _, edge := range edges {
		outTotal[edge.FromNodeID]++
		inTotal[edge.ToNodeID]++
	}
	outSeen := make(map[string]int, len(nodes))
	inSeen := make(map[string]int, len(nodes))

	placedEdges := make([]svgPlacedEdge, 0, len(edges))
	type labelRect struct{ x, y int }
	usedLabels := make([]labelRect, 0, len(edges))

	for i, edge := range edges {
		fromBox := boxes[edge.FromNodeID]
		toBox := boxes[edge.ToNodeID]
		outIdx := outSeen[edge.FromNodeID]
		outSeen[edge.FromNodeID] = outIdx + 1
		inIdx := inSeen[edge.ToNodeID]
		inSeen[edge.ToNodeID] = inIdx + 1

		srcOffset := edgePortOffset(outIdx, outTotal[edge.FromNodeID])
		dstOffset := edgePortOffset(inIdx, inTotal[edge.ToNodeID])
		pathD, mx, my := buildEdgeBezier(fromBox, toBox, srcOffset, dstOffset, i)

		label := formatEdgeDisplayLabel(edge)
		if label != "" {
			// Deterministically avoid exact label overlaps within the canvas.
			for attempt := 0; attempt < 8; attempt++ {
				collides := false
				for _, prev := range usedLabels {
					if absInt(mx-prev.x) < 92 && absInt(my-prev.y) < 18 {
						collides = true
						break
					}
				}
				if !collides {
					break
				}
				if attempt%2 == 0 {
					my += 18
				} else {
					my -= 18 * (attempt + 1)
				}
			}
			minY := bodyTop + 10
			maxY := legendY - 12
			if my < minY {
				my = minY
			}
			if my > maxY {
				my = maxY
			}
			usedLabels = append(usedLabels, labelRect{x: mx, y: my})
		}

		placedEdges = append(placedEdges, svgPlacedEdge{
			edge:         edge,
			style:        styleForGraphEdge(edge),
			pathD:        pathD,
			label:        label,
			labelX:       mx,
			labelY:       my,
			tooltipTitle: buildEdgeTooltip(edge, label),
		})
	}

	scopeDisplay := formatSVGScopeDisplay(graph.ScopeMeta)
	asOfDisplay := graph.AsOf
	ariaLabel := buildSVGAriaLabel(asOfDisplay, scopeDisplay, len(nodes), len(edges), len(flags))

	var b strings.Builder
	b.Grow(4096 + len(nodes)*512 + len(edges)*384)

	fmt.Fprintf(&b, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 %d %d" width="%d" height="%d" role="img" aria-label="%s">`+"\n",
		svgTotalWidth, totalHeight, svgTotalWidth, totalHeight, escapeSVGText(ariaLabel))
	fmt.Fprintf(&b, `<title>%s</title>`+"\n", escapeSVGText(ariaLabel))
	fmt.Fprintf(&b, `<desc>Deterministic 4-column household relationship graph showing %d nodes, %d edges, and %d health flags under scope %s.</desc>`+"\n",
		len(nodes), len(edges), len(flags), escapeSVGText(scopeDisplay))

	writeSVGDefs(&b)

	// Canvas background.
	fmt.Fprintf(&b, `<rect x="0" y="0" width="%d" height="%d" fill="#faf9f5"/>`+"\n", svgTotalWidth, totalHeight)

	// Header section.
	b.WriteString(`<g class="svg-header">` + "\n")
	fmt.Fprintf(&b, `<text x="%d" y="%d" font-family="%s" font-size="18" font-weight="700" fill="#192f32">Household Relationship Graph</text>`+"\n",
		svgPaddingX, svgPaddingTop+20, svgFontFamily)
	subtitle := buildSVGHeaderSubtitle(asOfDisplay, scopeDisplay, len(nodes), len(edges), len(flags), actionTotal, warningTotal, infoTotal)
	fmt.Fprintf(&b, `<text x="%d" y="%d" font-family="%s" font-size="12" fill="#465e60">%s</text>`+"\n",
		svgPaddingX, svgPaddingTop+40, svgFontFamily, escapeSVGText(subtitle))
	if graph.ScopeMeta.ViewScope == ViewScopeCustom {
		writeSVGCustomScopeBadge(&b, graph.ScopeMeta.PolicyDigest, svgTotalWidth-svgPaddingX, svgPaddingTop+6)
	}
	fmt.Fprintf(&b, `<line x1="%d" y1="%d" x2="%d" y2="%d" stroke="#c3ceca" stroke-width="1"/>`+"\n",
		svgPaddingX, svgPaddingTop+svgHeaderHeight-6, svgTotalWidth-svgPaddingX, svgPaddingTop+svgHeaderHeight-6)
	b.WriteString(`</g>` + "\n")

	// 4 Column lanes and headers.
	b.WriteString(`<g class="svg-columns">` + "\n")
	laneTop := svgPaddingTop + svgHeaderHeight
	laneHeight := svgColumnHeaderHeight + bodyHeight + 12
	for c := 0; c < 4; c++ {
		cx := svgColumnX(c)
		fmt.Fprintf(&b, `<g class="svg-column" data-column="%d">`+"\n", c)
		fmt.Fprintf(&b, `<rect x="%d" y="%d" width="%d" height="%d" rx="8" fill="#f1f3ef" stroke="#d9e0dd" stroke-width="1"/>`+"\n",
			cx-8, laneTop, svgColumnWidth+16, laneHeight)
		fmt.Fprintf(&b, `<text x="%d" y="%d" font-family="%s" font-size="11" font-weight="700" fill="#465e60">%s (%d)</text>`+"\n",
			cx, laneTop+20, svgFontFamily, escapeSVGText(svgColumnTitles[c]), len(colNodes[c]))
		b.WriteString(`</g>` + "\n")
	}
	b.WriteString(`</g>` + "\n")

	// Edges layer (curves).
	b.WriteString(`<g class="svg-edges">` + "\n")
	for _, pe := range placedEdges {
		fmt.Fprintf(&b, `<g class="%s" data-edge-kind="%s" data-from="%s" data-to="%s"`,
			pe.style.className,
			escapeSVGText(string(pe.edge.Kind)),
			escapeSVGText(pe.edge.FromNodeID),
			escapeSVGText(pe.edge.ToNodeID))
		if pe.style.fundingStatus != "" {
			fmt.Fprintf(&b, ` data-funding-status="%s"`, escapeSVGText(pe.style.fundingStatus))
		}
		if pe.edge.Bps != nil {
			fmt.Fprintf(&b, ` data-bps="%d"`, *pe.edge.Bps)
		}
		b.WriteString(">\n")
		fmt.Fprintf(&b, `<title>%s</title>`+"\n", escapeSVGText(pe.tooltipTitle))
		fmt.Fprintf(&b, `<path d="%s" fill="none" stroke="%s" stroke-width="%d"`,
			pe.pathD, pe.style.stroke, pe.style.strokeWidth)
		if pe.style.dashArray != "" {
			fmt.Fprintf(&b, ` stroke-dasharray="%s"`, pe.style.dashArray)
		}
		if pe.style.lineCap != "" {
			fmt.Fprintf(&b, ` stroke-linecap="%s"`, pe.style.lineCap)
		}
		fmt.Fprintf(&b, ` marker-end="url(#%s)"/>`+"\n", pe.style.markerID)
		b.WriteString(`</g>` + "\n")
	}
	b.WriteString(`</g>` + "\n")

	// Nodes layer (cards).
	b.WriteString(`<g class="svg-nodes">` + "\n")
	for _, box := range orderedBoxes {
		writeSVGNodeCard(&b, box, flagsByNode[box.node.ID])
	}
	b.WriteString(`</g>` + "\n")

	// Edge labels layer (above curves for legibility).
	b.WriteString(`<g class="svg-edge-labels">` + "\n")
	for _, pe := range placedEdges {
		if pe.label == "" {
			continue
		}
		displayLabel := truncateSVGRunes(pe.label, 30)
		pillW := max(44, utf8.RuneCountInString(displayLabel)*6+14)
		pillH := 18
		px := pe.labelX - pillW/2
		py := pe.labelY - pillH/2
		if px < svgPaddingX {
			px = svgPaddingX
		}
		if px+pillW > svgTotalWidth-svgPaddingX {
			px = svgTotalWidth - svgPaddingX - pillW
		}
		fmt.Fprintf(&b, `<g class="svg-edge-label" data-edge-kind="%s">`+"\n", escapeSVGText(string(pe.edge.Kind)))
		fmt.Fprintf(&b, `<rect x="%d" y="%d" width="%d" height="%d" rx="4" fill="#ffffff" stroke="%s" stroke-width="1"/>`+"\n",
			px, py, pillW, pillH, pe.style.labelBorder)
		fmt.Fprintf(&b, `<text x="%d" y="%d" text-anchor="middle" font-family="%s" font-size="10" font-weight="600" fill="%s">%s</text>`+"\n",
			px+pillW/2, py+12, svgFontFamily, pe.style.labelFill, escapeSVGText(displayLabel))
		b.WriteString(`</g>` + "\n")
	}
	b.WriteString(`</g>` + "\n")

	// Legend footer.
	writeSVGLegend(&b, legendY)

	b.WriteString(`</svg>` + "\n")
	return b.String(), nil
}

func truncateSVGPolicyDigest(digest string) string {
	if len(digest) > 12 {
		return digest[:12]
	}
	return digest
}

func formatSVGScopeDisplay(meta ScopeProjectionMeta) string {
	if meta.ViewScope == ViewScopeCustom {
		shortDigest := truncateSVGPolicyDigest(meta.PolicyDigest)
		if shortDigest != "" {
			return "custom (" + shortDigest + ")"
		}
		return string(ViewScopeCustom)
	}
	if meta.ViewScope == "" {
		return string(ViewScopeFull)
	}
	return string(meta.ViewScope)
}

func writeSVGCustomScopeBadge(b *strings.Builder, policyDigest string, rightX, topY int) {
	shortDigest := truncateSVGPolicyDigest(policyDigest)
	badgeText := "CUSTOM · " + shortDigest
	bw := max(140, utf8.RuneCountInString(badgeText)*6+16)
	bx := rightX - bw
	bh := 22
	fmt.Fprintf(b, `<g class="svg-scope-badge" data-view-scope="custom" data-policy-digest="%s">`+"\n", escapeSVGText(shortDigest))
	fmt.Fprintf(b, `<rect x="%d" y="%d" width="%d" height="%d" rx="4" fill="#f2ecfb" stroke="#5b3d8a" stroke-width="1"/>`+"\n",
		bx, topY, bw, bh)
	fmt.Fprintf(b, `<text x="%d" y="%d" text-anchor="middle" font-family="%s" font-size="10" font-weight="700" fill="#5b3d8a">%s</text>`+"\n",
		bx+bw/2, topY+15, svgFontFamily, escapeSVGText(badgeText))
	b.WriteString(`</g>` + "\n")
}

func renderEmptyHouseholdGraphSVG(graph HouseholdGraphResult, flagCount int) string {
	scopeDisplay := formatSVGScopeDisplay(graph.ScopeMeta)
	ariaLabel := fmt.Sprintf("Household relationship graph (empty) under scope %s", scopeDisplay)
	if graph.AsOf != "" {
		ariaLabel = fmt.Sprintf("Household relationship graph as of %s (empty) under scope %s", graph.AsOf, scopeDisplay)
	}

	scopeEyebrow := strings.ToUpper(scopeDisplay)
	if graph.ScopeMeta.ViewScope == ViewScopeCustom {
		scopeEyebrow = "CUSTOM (" + truncateSVGPolicyDigest(graph.ScopeMeta.PolicyDigest) + ")"
	}
	eyebrow := fmt.Sprintf("HOUSEHOLD GRAPH · SCOPE: %s", scopeEyebrow)
	if graph.AsOf != "" {
		eyebrow = fmt.Sprintf("HOUSEHOLD GRAPH · AS OF %s · SCOPE: %s", graph.AsOf, scopeEyebrow)
	}

	var b strings.Builder
	b.Grow(1024)
	fmt.Fprintf(&b, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 %d %d" width="%d" height="%d" role="img" aria-label="%s">`+"\n",
		svgEmptyWidth, svgEmptyHeight, svgEmptyWidth, svgEmptyHeight, escapeSVGText(ariaLabel))
	fmt.Fprintf(&b, `<title>%s</title>`+"\n", escapeSVGText(ariaLabel))
	fmt.Fprintf(&b, `<desc>No visible household nodes exist for the selected date and view scope (%s).</desc>`+"\n", escapeSVGText(scopeDisplay))
	fmt.Fprintf(&b, `<rect x="0" y="0" width="%d" height="%d" fill="#faf9f5"/>`+"\n", svgEmptyWidth, svgEmptyHeight)
	b.WriteString(`<g class="svg-empty-state" data-empty="true">` + "\n")
	fmt.Fprintf(&b, `<rect x="20" y="20" width="%d" height="%d" rx="10" fill="#ffffff" stroke="#c3ceca" stroke-width="1"/>`+"\n",
		svgEmptyWidth-40, svgEmptyHeight-40)
	fmt.Fprintf(&b, `<text x="44" y="58" font-family="%s" font-size="11" font-weight="700" fill="#135f56">%s</text>`+"\n",
		svgFontFamily, escapeSVGText(eyebrow))
	if graph.ScopeMeta.ViewScope == ViewScopeCustom {
		writeSVGCustomScopeBadge(&b, graph.ScopeMeta.PolicyDigest, svgEmptyWidth-44, 42)
	}
	fmt.Fprintf(&b, `<text x="44" y="96" font-family="%s" font-size="18" font-weight="700" fill="#192f32">No visible household records in this view</text>`+"\n",
		svgFontFamily)
	fmt.Fprintf(&b, `<text x="44" y="126" font-family="%s" font-size="13" fill="#465e60">No entities, estate instruments, assets, documents, or contacts match the selected scope.</text>`+"\n",
		svgFontFamily)
	fmt.Fprintf(&b, `<text x="44" y="152" font-family="%s" font-size="12" fill="#465e60">0 nodes · 0 edges · %d health flags</text>`+"\n",
		svgFontFamily, flagCount)
	b.WriteString(`</g>` + "\n")
	b.WriteString(`</svg>` + "\n")
	return b.String()
}

func graphNodeColumn(kind GraphNodeKind) int {
	switch kind {
	case GraphNodeEntity:
		return 0
	case GraphNodeEstateInstrument:
		return 1
	case GraphNodeAccount,
		GraphNodeProperty,
		GraphNodePolicy,
		GraphNodeGrant,
		GraphNodeOtherAsset,
		GraphNodeLoan,
		GraphNodeObligation:
		return 2
	case GraphNodeDocument,
		GraphNodeContact:
		return 3
	default:
		return 2
	}
}

func svgColumnX(col int) int {
	return svgPaddingX + col*(svgColumnWidth+svgColumnGap)
}

func writeSVGDefs(b *strings.Builder) {
	b.WriteString(`<defs>` + "\n")
	writeArrowMarker(b, "arrow-ownership", "#135f56")
	writeArrowMarker(b, "arrow-funded", "#166534")
	writeArrowMarker(b, "arrow-pending", "#8a4f08")
	writeArrowMarker(b, "arrow-beneficiary", "#1c4d7a")
	writeArrowMarker(b, "arrow-muted", "#6e8284")
	b.WriteString(`</defs>` + "\n")
}

func writeArrowMarker(b *strings.Builder, id, color string) {
	fmt.Fprintf(b, `<marker id="%s" viewBox="0 0 10 10" refX="9" refY="5" markerWidth="6" markerHeight="6" orient="auto"><path d="M 0 1 L 10 5 L 0 9 z" fill="%s"/></marker>`+"\n",
		id, color)
}

func writeSVGNodeCard(b *strings.Builder, box svgNodeBox, fc *svgFlagCounts) {
	accent, badgeBg := nodeKindColors(box.node.Kind)
	tooltip := buildNodeTooltip(box.node, fc)

	fmt.Fprintf(b, `<g class="svg-node" data-node-id="%s" data-node-kind="%s" data-column="%d">`+"\n",
		escapeSVGText(box.node.ID),
		escapeSVGText(string(box.node.Kind)),
		box.column)
	fmt.Fprintf(b, `<title>%s</title>`+"\n", escapeSVGText(tooltip))
	fmt.Fprintf(b, `<rect x="%d" y="%d" width="%d" height="%d" rx="8" fill="#ffffff" stroke="#c3ceca" stroke-width="1"/>`+"\n",
		box.x, box.y, box.width, box.height)
	fmt.Fprintf(b, `<rect x="%d" y="%d" width="5" height="%d" rx="2" fill="%s"/>`+"\n",
		box.x, box.y+1, box.height-2, accent)

	// Top eyebrow: kind (and subtype when present).
	hasFlags := fc != nil && (fc.action+fc.warning+fc.info) > 0
	eyebrow := string(box.node.Kind)
	if box.node.Subtype != "" {
		eyebrow = fmt.Sprintf("%s · %s", box.node.Kind, box.node.Subtype)
	}
	maxEyebrowRunes := 34
	maxEyebrowWidth := box.width - 24
	if hasFlags {
		maxEyebrowRunes = 24
		maxEyebrowWidth = box.width - 88
	}
	eyebrow = truncateSVGRunes(eyebrow, maxEyebrowRunes)
	fmt.Fprintf(b, `<rect x="%d" y="%d" width="%d" height="16" rx="4" fill="%s"/>`+"\n",
		box.x+12, box.y+8, min(maxEyebrowWidth, max(54, utf8.RuneCountInString(eyebrow)*6+10)), badgeBg)
	fmt.Fprintf(b, `<text x="%d" y="%d" font-family="%s" font-size="10" font-weight="700" fill="%s">%s</text>`+"\n",
		box.x+17, box.y+20, svgFontFamily, accent, escapeSVGText(eyebrow))

	// Optional health flag badge on top-right.
	if hasFlags {
		badgeText, textColor, bgColor := formatNodeFlagBadge(fc)
		bw := max(48, utf8.RuneCountInString(badgeText)*6+10)
		bx := box.x + box.width - bw - 8
		fmt.Fprintf(b, `<rect x="%d" y="%d" width="%d" height="16" rx="4" fill="%s"/>`+"\n",
			bx, box.y+8, bw, bgColor)
		fmt.Fprintf(b, `<text x="%d" y="%d" text-anchor="middle" font-family="%s" font-size="10" font-weight="700" fill="%s">%s</text>`+"\n",
			bx+bw/2, box.y+20, svgFontFamily, textColor, escapeSVGText(badgeText))
	}

	// Main node label.
	labelText := box.node.Label
	if labelText == "" {
		labelText = box.node.ID
	}
	fmt.Fprintf(b, `<text x="%d" y="%d" font-family="%s" font-size="13" font-weight="600" fill="#192f32">%s</text>`+"\n",
		box.x+14, box.y+42, svgFontFamily, escapeSVGText(truncateSVGRunes(labelText, 34)))

	// Bottom detail line: valuation (exact USD or Unavailable) or compact node ID.
	detailText := formatNodeDetailLine(box.node)
	detailColor := "#465e60"
	if box.node.Valuation != nil {
		if _, known := box.node.Valuation.Value(); !known {
			detailColor = "#8a4f08"
		}
	}
	fmt.Fprintf(b, `<text x="%d" y="%d" font-family="%s" font-size="11" fill="%s">%s</text>`+"\n",
		box.x+14, box.y+60, svgFontFamily, detailColor, escapeSVGText(truncateSVGRunes(detailText, 38)))

	b.WriteString(`</g>` + "\n")
}

func writeSVGLegend(b *strings.Builder, y int) {
	b.WriteString(`<g class="svg-legend">` + "\n")
	fmt.Fprintf(b, `<rect x="%d" y="%d" width="%d" height="%d" rx="8" fill="#ffffff" stroke="#c3ceca" stroke-width="1"/>`+"\n",
		svgPaddingX, y, svgTotalWidth-2*svgPaddingX, svgLegendHeight)
	fmt.Fprintf(b, `<text x="%d" y="%d" font-family="%s" font-size="11" font-weight="700" fill="#465e60">LEGEND</text>`+"\n",
		svgPaddingX+16, y+30, svgFontFamily)

	type legendItem struct {
		x           int
		stroke      string
		strokeWidth int
		dashArray   string
		lineCap     string
		label       string
	}
	items := []legendItem{
		{x: svgPaddingX + 90, stroke: "#135f56", strokeWidth: 2, label: "Ownership (solid)"},
		{x: svgPaddingX + 290, stroke: "#166534", strokeWidth: 2, label: "Trust Funding: Funded (solid)"},
		{x: svgPaddingX + 560, stroke: "#8a4f08", strokeWidth: 2, dashArray: "7,4", label: "Trust Funding: Pending (dashed)"},
		{x: svgPaddingX + 850, stroke: "#1c4d7a", strokeWidth: 2, dashArray: "2,4", lineCap: "round", label: "Beneficiary (% bps, dotted)"},
		{x: svgPaddingX + 1110, stroke: "#6e8284", strokeWidth: 1, label: "Fiduciary / Document / Other"},
	}
	lineY := y + 26
	for _, it := range items {
		fmt.Fprintf(b, `<line x1="%d" y1="%d" x2="%d" y2="%d" stroke="%s" stroke-width="%d"`,
			it.x, lineY, it.x+32, lineY, it.stroke, it.strokeWidth)
		if it.dashArray != "" {
			fmt.Fprintf(b, ` stroke-dasharray="%s"`, it.dashArray)
		}
		if it.lineCap != "" {
			fmt.Fprintf(b, ` stroke-linecap="%s"`, it.lineCap)
		}
		b.WriteString("/>\n")
		fmt.Fprintf(b, `<text x="%d" y="%d" font-family="%s" font-size="11" fill="#192f32">%s</text>`+"\n",
			it.x+40, y+30, svgFontFamily, escapeSVGText(it.label))
	}
	b.WriteString(`</g>` + "\n")
}

func nodeKindColors(kind GraphNodeKind) (accent, badgeBg string) {
	switch kind {
	case GraphNodeEntity:
		return "#135f56", "#e5f3ef"
	case GraphNodeEstateInstrument:
		return "#5b3d8a", "#f2ecfb"
	case GraphNodeAccount, GraphNodeProperty, GraphNodeGrant, GraphNodeOtherAsset:
		return "#1c4d7a", "#e8f2fb"
	case GraphNodePolicy:
		return "#166534", "#e7f6ec"
	case GraphNodeLoan, GraphNodeObligation:
		return "#8a4f08", "#fef4e5"
	case GraphNodeDocument, GraphNodeContact:
		return "#465e60", "#f1f3ef"
	default:
		return "#465e60", "#f1f3ef"
	}
}

func styleForGraphEdge(edge GraphEdge) svgEdgeStyle {
	switch edge.Kind {
	case GraphEdgeOwnership:
		return svgEdgeStyle{
			className:   "svg-edge edge-ownership",
			stroke:      "#135f56",
			strokeWidth: 2,
			markerID:    "arrow-ownership",
			labelFill:   "#135f56",
			labelBorder: "#135f56",
		}
	case GraphEdgeTrustFunding:
		if isPendingTrustFunding(edge) {
			return svgEdgeStyle{
				className:     "svg-edge edge-trust-funding-pending",
				stroke:        "#8a4f08",
				strokeWidth:   2,
				dashArray:     "7,4",
				markerID:      "arrow-pending",
				labelFill:     "#8a4f08",
				labelBorder:   "#8a4f08",
				fundingStatus: string(OwnershipFundingPending),
			}
		}
		return svgEdgeStyle{
			className:     "svg-edge edge-trust-funding-funded",
			stroke:        "#166534",
			strokeWidth:   2,
			markerID:      "arrow-funded",
			labelFill:     "#166534",
			labelBorder:   "#166534",
			fundingStatus: string(OwnershipFundingFunded),
		}
	case GraphEdgeBeneficiary:
		return svgEdgeStyle{
			className:   "svg-edge edge-beneficiary",
			stroke:      "#1c4d7a",
			strokeWidth: 2,
			dashArray:   "2,4",
			lineCap:     "round",
			markerID:    "arrow-beneficiary",
			labelFill:   "#1c4d7a",
			labelBorder: "#1c4d7a",
		}
	default:
		return svgEdgeStyle{
			className:   "svg-edge edge-muted",
			stroke:      "#6e8284",
			strokeWidth: 1,
			markerID:    "arrow-muted",
			labelFill:   "#465e60",
			labelBorder: "#c3ceca",
		}
	}
}

func isPendingTrustFunding(edge GraphEdge) bool {
	if edge.Kind != GraphEdgeTrustFunding {
		return false
	}
	if strings.EqualFold(edge.Metadata["fundingStatus"], string(OwnershipFundingPending)) {
		return true
	}
	return strings.EqualFold(strings.TrimSpace(edge.Label), string(OwnershipFundingPending))
}

func formatEdgeDisplayLabel(edge GraphEdge) string {
	switch edge.Kind {
	case GraphEdgeBeneficiary:
		pct := ""
		if edge.Bps != nil {
			pct = formatGraphBpsPercent(*edge.Bps)
		} else if raw, ok := edge.Metadata["bps"]; ok {
			if parsed, err := strconv.Atoi(strings.TrimSpace(raw)); err == nil && parsed >= MinOwnershipShareBps && parsed <= MaxOwnershipBps {
				pct = formatGraphBpsPercent(parsed)
			}
		}
		if pct != "" {
			if edge.Label == "" {
				if tier := strings.TrimSpace(edge.Metadata["tier"]); tier != "" {
					return tier + " " + pct
				}
				return pct
			}
			if strings.Contains(edge.Label, pct) {
				return edge.Label
			}
			return edge.Label + " " + pct
		}
		if edge.Label != "" {
			return edge.Label
		}
		return "beneficiary"
	case GraphEdgeOwnership:
		if edge.Bps != nil {
			pct := formatGraphBpsPercent(*edge.Bps)
			if edge.Label == "" {
				return pct
			}
			if strings.Contains(edge.Label, pct) {
				return edge.Label
			}
			return fmt.Sprintf("%s (%s)", pct, edge.Label)
		}
		return edge.Label
	case GraphEdgeTrustFunding:
		if edge.Label != "" {
			return edge.Label
		}
		if isPendingTrustFunding(edge) {
			return string(OwnershipFundingPending)
		}
		return string(OwnershipFundingFunded)
	default:
		return edge.Label
	}
}

func buildEdgeBezier(from, to svgNodeBox, srcOffset, dstOffset, edgeIdx int) (pathD string, midX, midY int) {
	if from.node.ID == to.node.ID {
		y1 := from.y + from.height/2 - 10
		y2 := from.y + from.height/2 + 10
		if from.column == 3 {
			x := from.x
			cx := x - 44
			pathD = fmt.Sprintf("M %d %d C %d %d %d %d %d %d", x, y1, cx, y1-18, cx, y2+18, x, y2)
			midX = (x + 3*cx + 3*cx + x) / 8
			midY = (y1 + y2) / 2
			return pathD, midX, midY
		}
		x := from.x + from.width
		cx := x + 44
		pathD = fmt.Sprintf("M %d %d C %d %d %d %d %d %d", x, y1, cx, y1-18, cx, y2+18, x, y2)
		midX = (x + 3*cx + 3*cx + x) / 8
		midY = (y1 + y2) / 2
		return pathD, midX, midY
	}

	y1 := from.y + from.height/2 + srcOffset
	y2 := to.y + to.height/2 + dstOffset

	switch {
	case from.column < to.column:
		x1 := from.x + from.width
		x2 := to.x
		span := to.column - from.column
		if span == 1 {
			dx := (x2 - x1) / 2
			cx1 := x1 + dx
			cx2 := x2 - dx
			pathD = fmt.Sprintf("M %d %d C %d %d %d %d %d %d", x1, y1, cx1, y1, cx2, y2, x2, y2)
			midX = (x1 + 3*cx1 + 3*cx2 + x2) / 8
			midY = (y1 + y2) / 2
			return pathD, midX, midY
		}
		// Skip-column arc with deterministic integer vertical offset to reduce crossings.
		arch := -24 - (edgeIdx%3)*12
		cx1 := x1 + (x2-x1)/3
		cx2 := x2 - (x2-x1)/3
		cy1 := y1 + arch
		cy2 := y2 + arch
		pathD = fmt.Sprintf("M %d %d C %d %d %d %d %d %d", x1, y1, cx1, cy1, cx2, cy2, x2, y2)
		midX = (x1 + 3*cx1 + 3*cx2 + x2) / 8
		midY = (y1 + 3*cy1 + 3*cy2 + y2) / 8
		return pathD, midX, midY

	case from.column > to.column:
		x1 := from.x
		x2 := to.x + to.width
		arch := 24 + (edgeIdx%3)*12
		cx1 := x1 - (x1-x2)/3
		cx2 := x2 + (x1-x2)/3
		cy1 := y1 + arch
		cy2 := y2 + arch
		pathD = fmt.Sprintf("M %d %d C %d %d %d %d %d %d", x1, y1, cx1, cy1, cx2, cy2, x2, y2)
		midX = (x1 + 3*cx1 + 3*cx2 + x2) / 8
		midY = (y1 + 3*cy1 + 3*cy2 + y2) / 8
		return pathD, midX, midY

	default:
		// Same column: curve cleanly into the adjacent channel inside the viewBox.
		gutter := 36 + (edgeIdx%3)*10
		if from.column == 3 {
			x := from.x
			cx := x - gutter
			pathD = fmt.Sprintf("M %d %d C %d %d %d %d %d %d", x, y1, cx, y1, cx, y2, x, y2)
			midX = (x + 3*cx + 3*cx + x) / 8
			midY = (y1 + y2) / 2
			return pathD, midX, midY
		}
		x := from.x + from.width
		cx := x + gutter
		pathD = fmt.Sprintf("M %d %d C %d %d %d %d %d %d", x, y1, cx, y1, cx, y2, x, y2)
		midX = (x + 3*cx + 3*cx + x) / 8
		midY = (y1 + y2) / 2
		return pathD, midX, midY
	}
}

func edgePortOffset(idx, total int) int {
	if total <= 1 {
		return 0
	}
	span := min(40, (total-1)*10)
	return -span/2 + (idx*span)/(total-1)
}

func formatNodeDetailLine(node GraphNode) string {
	if node.Valuation != nil {
		if val, known := node.Valuation.Value(); known {
			return formatGraphUSD(val)
		}
		return "Unavailable"
	}
	return node.ID
}

func formatNodeFlagBadge(fc *svgFlagCounts) (text, textColor, bgColor string) {
	total := fc.action + fc.warning + fc.info
	switch {
	case fc.action > 0:
		return fmt.Sprintf("%d action", fc.action), "#9a2b20", "#fdeceb"
	case fc.warning > 0:
		return fmt.Sprintf("%d warn", fc.warning), "#8a4f08", "#fef4e5"
	default:
		return fmt.Sprintf("%d info", total), "#1c4d7a", "#e8f2fb"
	}
}

func buildNodeTooltip(node GraphNode, fc *svgFlagCounts) string {
	var parts []string
	if node.Label != "" {
		parts = append(parts, node.Label)
	}
	parts = append(parts, fmt.Sprintf("id: %s", node.ID))
	if node.Subtype != "" {
		parts = append(parts, fmt.Sprintf("kind: %s (%s)", node.Kind, node.Subtype))
	} else {
		parts = append(parts, fmt.Sprintf("kind: %s", node.Kind))
	}
	if node.Valuation != nil {
		if val, known := node.Valuation.Value(); known {
			parts = append(parts, fmt.Sprintf("valuation: %s", formatGraphUSD(val)))
		} else {
			parts = append(parts, "valuation: Unavailable")
		}
	}
	if len(node.Metadata) > 0 {
		keys := make([]string, 0, len(node.Metadata))
		for k := range node.Metadata {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			parts = append(parts, fmt.Sprintf("%s: %s", k, node.Metadata[k]))
		}
	}
	if fc != nil && len(fc.messages) > 0 {
		parts = append(parts, strings.Join(fc.messages, "; "))
	}
	return strings.Join(parts, " | ")
}

func buildEdgeTooltip(edge GraphEdge, displayLabel string) string {
	var parts []string
	parts = append(parts, fmt.Sprintf("%s: %s -> %s", edge.Kind, edge.FromNodeID, edge.ToNodeID))
	if displayLabel != "" {
		parts = append(parts, displayLabel)
	}
	if len(edge.Metadata) > 0 {
		keys := make([]string, 0, len(edge.Metadata))
		for k := range edge.Metadata {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			parts = append(parts, fmt.Sprintf("%s: %s", k, edge.Metadata[k]))
		}
	}
	return strings.Join(parts, " | ")
}

func buildSVGAriaLabel(asOf, scope string, nodes, edges, flags int) string {
	if asOf != "" {
		return fmt.Sprintf("Household relationship graph as of %s (scope: %s, %d nodes, %d edges, %d health flags)",
			asOf, scope, nodes, edges, flags)
	}
	return fmt.Sprintf("Household relationship graph (scope: %s, %d nodes, %d edges, %d health flags)",
		scope, nodes, edges, flags)
}

func buildSVGHeaderSubtitle(asOf, scope string, nodes, edges, flags, action, warning, info int) string {
	var parts []string
	if asOf != "" {
		parts = append(parts, "As of "+asOf)
	}
	parts = append(parts, "Scope: "+scope)
	parts = append(parts, fmt.Sprintf("%d nodes", nodes))
	parts = append(parts, fmt.Sprintf("%d edges", edges))
	if flags == 0 {
		parts = append(parts, "0 flags")
	} else {
		var breakdown []string
		if action > 0 {
			breakdown = append(breakdown, fmt.Sprintf("%d action", action))
		}
		if warning > 0 {
			breakdown = append(breakdown, fmt.Sprintf("%d warning", warning))
		}
		if info > 0 {
			breakdown = append(breakdown, fmt.Sprintf("%d info", info))
		}
		if len(breakdown) > 0 {
			parts = append(parts, fmt.Sprintf("%d flags (%s)", flags, strings.Join(breakdown, ", ")))
		} else {
			parts = append(parts, fmt.Sprintf("%d flags", flags))
		}
	}
	return strings.Join(parts, " · ")
}

func formatGraphUSD(u USD) string {
	cents := u.Cents()
	neg := cents < 0
	var abs uint64
	if neg {
		abs = uint64(-(cents + 1)) + 1
	} else {
		abs = uint64(cents)
	}
	dollars := abs / 100
	rem := abs % 100
	whole := strconv.FormatUint(dollars, 10)

	var b strings.Builder
	if neg {
		b.WriteByte('-')
	}
	b.WriteByte('$')
	lead := len(whole) % 3
	if lead == 0 {
		lead = 3
	}
	b.WriteString(whole[:lead])
	for i := lead; i < len(whole); i += 3 {
		b.WriteByte(',')
		b.WriteString(whole[i : i+3])
	}
	fmt.Fprintf(&b, ".%02d", rem)
	return b.String()
}

func sanitizeSVGText(s string) string {
	if s == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(s))
	prevSpace := false
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && size == 1 {
			i++
			continue
		}
		i += size
		if r == '\r' || r == '\n' || r == '\t' {
			if !prevSpace {
				b.WriteByte(' ')
				prevSpace = true
			}
			continue
		}
		if r < 0x20 || r == 0x7F || r == 0xFFFE || r == 0xFFFF {
			continue
		}
		b.WriteRune(r)
		prevSpace = r == ' '
	}
	return b.String()
}

func escapeSVGText(s string) string {
	return html.EscapeString(sanitizeSVGText(s))
}

func truncateSVGRunes(s string, maxRunes int) string {
	cleaned := sanitizeSVGText(s)
	if maxRunes <= 3 || utf8.RuneCountInString(cleaned) <= maxRunes {
		return cleaned
	}
	count := 0
	for idx := range cleaned {
		if count == maxRunes-3 {
			return cleaned[:idx] + "..."
		}
		count++
	}
	return cleaned
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}
