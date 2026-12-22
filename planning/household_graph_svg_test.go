package planning_test

import (
	"context"
	"encoding/xml"
	"errors"
	"io"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/KameronKales/planfi-cli/planning"
)

var (
	svgFloatCoordRE = regexp.MustCompile(`\d+\.\d+`)
	svgIntBezierRE  = regexp.MustCompile(`^M -?\d+ -?\d+ C -?\d+ -?\d+ -?\d+ -?\d+ -?\d+ -?\d+$`)
)

type parsedSVGElement struct {
	Name  string
	Attrs map[string]string
}

// assertValidSafeSVG parses svg strictly with encoding/xml and verifies
// UTF-8 validity, root <svg> accessibility attributes, positive integer
// viewBox, zero <script>, zero <foreignObject>, zero on*= attributes, and
// zero external URLs or href/xlink:href/src attributes.
func assertValidSafeSVG(t *testing.T, svg string) ([]parsedSVGElement, int, int) {
	t.Helper()
	if !utf8.ValidString(svg) {
		t.Fatalf("SVG is not valid UTF-8")
	}

	lower := strings.ToLower(svg)
	lowerNoNS := strings.ReplaceAll(lower, `xmlns="http://www.w3.org/2000/svg"`, "")
	for _, forbidden := range []string{
		"<script",
		"</script",
		"<foreignobject",
		"</svg><script",
		`href=`,
		`xlink:href`,
		`src=`,
		`@import`,
		`url(http`,
	} {
		if strings.Contains(lowerNoNS, forbidden) {
			t.Fatalf("SVG contains forbidden substring %q", forbidden)
		}
	}

	dec := xml.NewDecoder(strings.NewReader(svg))
	var elems []parsedSVGElement
	var rootFound bool
	var viewW, viewH int

	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("SVG is not well-formed XML: %v\n%s", err, svg)
		}
		se, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		nameLower := strings.ToLower(se.Name.Local)
		if nameLower == "script" || nameLower == "foreignobject" || nameLower == "iframe" || nameLower == "a" || nameLower == "image" || nameLower == "use" {
			t.Fatalf("SVG contains forbidden element <%s>", se.Name.Local)
		}

		attrs := make(map[string]string, len(se.Attr))
		for _, a := range se.Attr {
			localLower := strings.ToLower(a.Name.Local)
			if strings.HasPrefix(localLower, "on") {
				t.Fatalf("SVG element <%s> contains forbidden event attribute %q=%q", se.Name.Local, a.Name.Local, a.Value)
			}
			if localLower == "href" || localLower == "src" {
				t.Fatalf("SVG element <%s> contains forbidden link attribute %q=%q", se.Name.Local, a.Name.Local, a.Value)
			}
			valLower := strings.ToLower(a.Value)
			if !(se.Name.Local == "svg" && localLower == "xmlns" && a.Value == "http://www.w3.org/2000/svg") {
				if strings.Contains(valLower, "http://") || strings.Contains(valLower, "https://") {
					t.Fatalf("SVG element <%s> attribute %q contains external URL %q", se.Name.Local, a.Name.Local, a.Value)
				}
			}
			attrs[a.Name.Local] = a.Value
		}

		if !rootFound {
			rootFound = true
			if se.Name.Local != "svg" {
				t.Fatalf("root element = <%s>, want <svg>", se.Name.Local)
			}
			if se.Name.Space != "http://www.w3.org/2000/svg" {
				t.Fatalf("root xmlns = %q, want http://www.w3.org/2000/svg", se.Name.Space)
			}
			if attrs["role"] != "img" {
				t.Fatalf("root role = %q, want img", attrs["role"])
			}
			if strings.TrimSpace(attrs["aria-label"]) == "" {
				t.Fatalf("root aria-label must be non-empty")
			}
			parts := strings.Fields(attrs["viewBox"])
			if len(parts) != 4 || parts[0] != "0" || parts[1] != "0" {
				t.Fatalf("unexpected viewBox %q, want '0 0 W H'", attrs["viewBox"])
			}
			var errW, errH error
			viewW, errW = strconv.Atoi(parts[2])
			viewH, errH = strconv.Atoi(parts[3])
			if errW != nil || errH != nil || viewW <= 0 || viewH <= 0 {
				t.Fatalf("viewBox dimensions must be positive integers, got %q", attrs["viewBox"])
			}
		}

		// Verify all geometric coordinate attributes are exact integers (zero float drift).
		for _, coordAttr := range []string{"x", "y", "width", "height", "x1", "y1", "x2", "y2", "rx", "ry", "stroke-width"} {
			if val, exists := attrs[coordAttr]; exists {
				if svgFloatCoordRE.MatchString(val) {
					t.Fatalf("element <%s> attribute %s=%q contains floating-point coordinate", se.Name.Local, coordAttr, val)
				}
				if _, err := strconv.Atoi(val); err != nil {
					t.Fatalf("element <%s> attribute %s=%q is not an exact integer: %v", se.Name.Local, coordAttr, val, err)
				}
			}
		}

		elems = append(elems, parsedSVGElement{Name: se.Name.Local, Attrs: attrs})
	}

	if !rootFound {
		t.Fatalf("SVG contained no root element")
	}
	return elems, viewW, viewH
}

func svgIntPtr(v int) *int { return &v }

func svgKnownBalance(cents int64) *planning.Balance {
	var b planning.Balance
	raw := `{"status":"known","value":{"currency":"USD","amount":"` + planning.USDFromCents(cents).String() + `"}}`
	if err := b.UnmarshalJSON([]byte(raw)); err != nil {
		panic(err)
	}
	return &b
}

func TestRenderHouseholdGraphSVGEmptyFallback(t *testing.T) {
	// Case 1: zero-value HouseholdGraphResult{}.
	svgZero, err := planning.RenderHouseholdGraphSVG(planning.HouseholdGraphResult{})
	if err != nil {
		t.Fatalf("RenderHouseholdGraphSVG(zero): %v", err)
	}
	elems, w, h := assertValidSafeSVG(t, svgZero)
	if w <= 0 || h <= 0 {
		t.Fatalf("degenerate empty viewBox %dx%d", w, h)
	}
	if !strings.Contains(svgZero, `data-empty="true"`) {
		t.Fatalf("expected empty-state card marker in fallback SVG")
	}
	if !strings.Contains(svgZero, "No visible household records in this view") {
		t.Fatalf("expected accessible empty-state message in fallback SVG")
	}
	_ = elems

	// Cross-run byte-identity for empty fallback.
	svgZero2, err := planning.RenderHouseholdGraphSVG(planning.HouseholdGraphResult{})
	if err != nil {
		t.Fatalf("second RenderHouseholdGraphSVG(zero): %v", err)
	}
	if svgZero != svgZero2 {
		t.Fatalf("empty fallback SVG is not byte-identical across repeated calls")
	}

	// Case 2: empty HouseholdGraph projection from an empty household store.
	ctx := context.Background()
	emptyH := graphNewHousehold(t)
	res, err := emptyH.HouseholdGraph(ctx, planning.HouseholdGraphRequest{
		AsOf:      "2026-06-15",
		ViewScope: planning.ViewScopeEstateAttorney,
	})
	if err != nil {
		t.Fatalf("HouseholdGraph(empty): %v", err)
	}
	svgEmpty, err := planning.RenderHouseholdGraphSVG(res)
	if err != nil {
		t.Fatalf("RenderHouseholdGraphSVG(empty household): %v", err)
	}
	assertValidSafeSVG(t, svgEmpty)
	if !strings.Contains(svgEmpty, "2026-06-15") || !strings.Contains(svgEmpty, "estate_attorney") {
		t.Fatalf("expected asOf and viewScope context in empty fallback SVG")
	}
}

func TestRenderHouseholdGraphSVGFourColumnLayoutAndIntegerCoords(t *testing.T) {
	nodes := []planning.GraphNode{
		{ID: "entity:alice", Kind: planning.GraphNodeEntity, Subtype: "person", Label: "Alice Example"},
		{ID: "entity:trust", Kind: planning.GraphNodeEntity, Subtype: "trust", Label: "Example Family Trust"},
		{ID: "instrument:rev-trust", Kind: planning.GraphNodeEstateInstrument, Subtype: "revocable_trust", Label: "Example Revocable Trust"},
		{ID: "account:taxable", Kind: planning.GraphNodeAccount, Subtype: "taxable", Label: "Taxable Brokerage", Valuation: svgKnownBalance(10000000)},
		{ID: "property:home", Kind: planning.GraphNodeProperty, Subtype: "primary_residence", Label: "Primary Residence", Valuation: &planning.Balance{}},
		{ID: "policy:life", Kind: planning.GraphNodePolicy, Subtype: "term_life", Label: "Term Life 20yr"},
		{ID: "grant:rsu", Kind: planning.GraphNodeGrant, Subtype: "rsu", Label: "ACME RSU Grant"},
		{ID: "other:car", Kind: planning.GraphNodeOtherAsset, Subtype: "vehicle", Label: "Family Sedan", Valuation: svgKnownBalance(0)},
		{ID: "loan:mortgage", Kind: planning.GraphNodeLoan, Subtype: "mortgage", Label: "Home Mortgage", Valuation: svgKnownBalance(-20000000)},
		{ID: "obligation:electric", Kind: planning.GraphNodeObligation, Subtype: "utility", Label: "City Power Utility"},
		{ID: "doc:deed", Kind: planning.GraphNodeDocument, Subtype: "deed", Label: "Recorded Home Deed"},
		{ID: "contact:attorney", Kind: planning.GraphNodeContact, Subtype: "estate_attorney", Label: "Morgan Counsel"},
	}

	edges := []planning.GraphEdge{
		{Kind: planning.GraphEdgeOwnership, FromNodeID: "entity:alice", ToNodeID: "property:home", Label: "50.00% (joint_tenancy)", Bps: svgIntPtr(5000)},
		{Kind: planning.GraphEdgeTrustFunding, FromNodeID: "instrument:rev-trust", ToNodeID: "property:home", Label: "funded", Metadata: map[string]string{"fundingStatus": "funded"}},
		{Kind: planning.GraphEdgeTrustFunding, FromNodeID: "instrument:rev-trust", ToNodeID: "account:taxable", Label: "pending", Metadata: map[string]string{"fundingStatus": "pending"}},
		{Kind: planning.GraphEdgeBeneficiary, FromNodeID: "policy:life", ToNodeID: "entity:alice", Bps: svgIntPtr(5000), Metadata: map[string]string{"tier": "primary", "bps": "5000"}},
		{Kind: planning.GraphEdgeFiduciaryAppointment, FromNodeID: "instrument:rev-trust", ToNodeID: "entity:alice", Label: "trustee #1"},
		{Kind: planning.GraphEdgeInsuredBy, FromNodeID: "entity:alice", ToNodeID: "policy:life", Label: "insured"},
		{Kind: planning.GraphEdgeInsuresAsset, FromNodeID: "policy:life", ToNodeID: "property:home", Label: "homeowners"},
		{Kind: planning.GraphEdgeSecuredBy, FromNodeID: "loan:mortgage", ToNodeID: "property:home", Label: "secured_by"},
		{Kind: planning.GraphEdgePaymentAutopay, FromNodeID: "loan:mortgage", ToNodeID: "account:taxable", Label: "autopay"},
		{Kind: planning.GraphEdgeDocumentProvenance, FromNodeID: "property:home", ToNodeID: "doc:deed", Label: "deed"},
		{Kind: planning.GraphEdgeAdvisorLink, FromNodeID: "doc:deed", ToNodeID: "contact:attorney", Label: "estate_attorney"},
	}

	flags := []planning.GraphHealthFlag{
		{Code: "pending_trust_retitling", Severity: planning.GraphFlagSeverityAction, Category: planning.GraphFlagCategoryOwnership, NodeID: "account:taxable", Message: "asset account:taxable has pending trust retitling"},
		{Code: "document_unverified", Severity: planning.GraphFlagSeverityWarning, Category: planning.GraphFlagCategoryDocuments, NodeID: "doc:deed", Message: "deed verification overdue"},
		{Code: "info_check", Severity: planning.GraphFlagSeverityInfo, Category: planning.GraphFlagCategoryContinuity, NodeID: "obligation:electric", Message: "utility autopay configured"},
	}

	graph := planning.HouseholdGraphResult{
		SchemaVersion: planning.HouseholdGraphSchemaVersion,
		AsOf:          "2026-06-15",
		ScopeMeta:     planning.ScopeProjectionMeta{ViewScope: planning.ViewScopeFull},
		Nodes:         nodes,
		Edges:         edges,
		HealthFlags:   flags,
	}

	svg, err := planning.RenderHouseholdGraphSVG(graph)
	if err != nil {
		t.Fatalf("RenderHouseholdGraphSVG: %v", err)
	}
	elems, _, _ := assertValidSafeSVG(t, svg)

	// Verify exact 4-column mapping for all 11 node kinds.
	wantCol := map[planning.GraphNodeKind]string{
		planning.GraphNodeEntity:           "0",
		planning.GraphNodeEstateInstrument: "1",
		planning.GraphNodeAccount:          "2",
		planning.GraphNodeProperty:         "2",
		planning.GraphNodePolicy:           "2",
		planning.GraphNodeGrant:            "2",
		planning.GraphNodeOtherAsset:       "2",
		planning.GraphNodeLoan:             "2",
		planning.GraphNodeObligation:       "2",
		planning.GraphNodeDocument:         "3",
		planning.GraphNodeContact:          "3",
	}

	seenKinds := make(map[planning.GraphNodeKind]bool)
	colX := make(map[string]int)
	for i, el := range elems {
		if el.Name == "g" && el.Attrs["class"] == "svg-node" {
			kind := planning.GraphNodeKind(el.Attrs["data-node-kind"])
			gotCol := el.Attrs["data-column"]
			if wantCol[kind] != gotCol {
				t.Fatalf("node %s (kind=%s) placed in column %q, want %q", el.Attrs["data-node-id"], kind, gotCol, wantCol[kind])
			}
			seenKinds[kind] = true
			// Next <rect> after <title> carries the card's integer x coordinate.
			for j := i + 1; j < len(elems); j++ {
				if elems[j].Name == "rect" {
					x, err := strconv.Atoi(elems[j].Attrs["x"])
					if err != nil {
						t.Fatalf("node card x=%q is not integer: %v", elems[j].Attrs["x"], err)
					}
					if prev, ok := colX[gotCol]; ok && prev != x {
						t.Fatalf("column %s nodes misaligned: x=%d vs x=%d", gotCol, prev, x)
					}
					colX[gotCol] = x
					break
				}
			}
		}
		if el.Name == "path" {
			d := el.Attrs["d"]
			if strings.HasPrefix(d, "M ") && strings.Contains(d, " C ") {
				if !svgIntBezierRE.MatchString(d) {
					t.Fatalf("edge Bezier path %q does not use strictly integer coordinates", d)
				}
			}
		}
	}
	if len(seenKinds) != 11 {
		t.Fatalf("expected all 11 node kinds rendered, got %d", len(seenKinds))
	}
	if !(colX["0"] < colX["1"] && colX["1"] < colX["2"] && colX["2"] < colX["3"]) {
		t.Fatalf("expected strictly increasing column x coordinates, got %v", colX)
	}

	// Verify exact-cent valuation fidelity: known $0.00, positive, negative, and Unavailable.
	for _, want := range []string{"$100,000.00", "$0.00", "-$200,000.00", "Unavailable"} {
		if !strings.Contains(svg, want) {
			t.Fatalf("expected rendered SVG to contain valuation %q", want)
		}
	}

	// Verify repeated calls and reversed/shuffled input order produce byte-identical SVG.
	for i := 0; i < 5; i++ {
		again, err := planning.RenderHouseholdGraphSVG(graph)
		if err != nil {
			t.Fatalf("repeat RenderHouseholdGraphSVG #%d: %v", i, err)
		}
		if again != svg {
			t.Fatalf("SVG differed on repeat call #%d", i)
		}
	}

	revNodes := slices.Clone(nodes)
	slices.Reverse(revNodes)
	revEdges := slices.Clone(edges)
	slices.Reverse(revEdges)
	revFlags := slices.Clone(flags)
	slices.Reverse(revFlags)
	revGraph := graph
	revGraph.Nodes = revNodes
	revGraph.Edges = revEdges
	revGraph.HealthFlags = revFlags

	revSVG, err := planning.RenderHouseholdGraphSVG(revGraph)
	if err != nil {
		t.Fatalf("RenderHouseholdGraphSVG(reversed): %v", err)
	}
	if revSVG != svg {
		t.Fatalf("SVG is not insertion-order invariant when Nodes/Edges/HealthFlags are reversed")
	}
}

func TestRenderHouseholdGraphSVGEdgeStylesAndBpsFormatting(t *testing.T) {
	graph := planning.HouseholdGraphResult{
		SchemaVersion: planning.HouseholdGraphSchemaVersion,
		AsOf:          "2026-06-15",
		ScopeMeta:     planning.ScopeProjectionMeta{ViewScope: planning.ViewScopeEstateAttorney},
		Nodes: []planning.GraphNode{
			{ID: "entity:alice", Kind: planning.GraphNodeEntity, Label: "Alice"},
			{ID: "entity:bob", Kind: planning.GraphNodeEntity, Label: "Bob"},
			{ID: "entity:child", Kind: planning.GraphNodeEntity, Label: "Child"},
			{ID: "instrument:trust", Kind: planning.GraphNodeEstateInstrument, Label: "Family Trust"},
			{ID: "account:ira", Kind: planning.GraphNodeAccount, Label: "Traditional IRA"},
			{ID: "account:taxable", Kind: planning.GraphNodeAccount, Label: "Taxable Account"},
			{ID: "property:home", Kind: planning.GraphNodeProperty, Label: "Home"},
			{ID: "doc:deed", Kind: planning.GraphNodeDocument, Label: "Deed"},
			{ID: "contact:atty", Kind: planning.GraphNodeContact, Label: "Counsel"},
		},
		Edges: []planning.GraphEdge{
			{Kind: planning.GraphEdgeOwnership, FromNodeID: "entity:alice", ToNodeID: "property:home", Bps: svgIntPtr(10000)},
			{Kind: planning.GraphEdgeTrustFunding, FromNodeID: "instrument:trust", ToNodeID: "property:home", Label: "funded", Metadata: map[string]string{"fundingStatus": "funded"}},
			{Kind: planning.GraphEdgeTrustFunding, FromNodeID: "instrument:trust", ToNodeID: "account:taxable", Label: "pending", Metadata: map[string]string{"fundingStatus": "pending"}},
			// Exact integer bps cases: 5000 -> 50.00%, 3333 -> 33.33%, 50 -> 0.50%, 1 -> 0.01%.
			{Kind: planning.GraphEdgeBeneficiary, FromNodeID: "account:ira", ToNodeID: "entity:alice", Bps: svgIntPtr(5000), Metadata: map[string]string{"tier": "primary"}},
			{Kind: planning.GraphEdgeBeneficiary, FromNodeID: "account:ira", ToNodeID: "entity:bob", Label: "primary", Bps: svgIntPtr(3333)},
			{Kind: planning.GraphEdgeBeneficiary, FromNodeID: "account:ira", ToNodeID: "entity:child", Label: "contingent", Metadata: map[string]string{"bps": "50"}},
			{Kind: planning.GraphEdgeBeneficiary, FromNodeID: "account:taxable", ToNodeID: "entity:child", Bps: svgIntPtr(1)},
			{Kind: planning.GraphEdgeFiduciaryAppointment, FromNodeID: "instrument:trust", ToNodeID: "entity:alice", Label: "trustee"},
			{Kind: planning.GraphEdgeDocumentProvenance, FromNodeID: "property:home", ToNodeID: "doc:deed", Label: "deed"},
			// Same-column Col 3 edge and Col 3 self-loop to verify left-gutter routing inside viewBox.
			{Kind: planning.GraphEdgeAdvisorLink, FromNodeID: "doc:deed", ToNodeID: "contact:atty", Label: "counsel"},
			{Kind: planning.GraphEdgeDocumentProvenance, FromNodeID: "doc:deed", ToNodeID: "doc:deed", Label: "self-ref"},
		},
	}

	svg, err := planning.RenderHouseholdGraphSVG(graph)
	if err != nil {
		t.Fatalf("RenderHouseholdGraphSVG: %v", err)
	}
	elems, viewW, viewH := assertValidSafeSVG(t, svg)

	// Verify all edge Bezier control points remain within the SVG viewBox bounds.
	for _, el := range elems {
		if el.Name == "path" && svgIntBezierRE.MatchString(el.Attrs["d"]) {
			fields := strings.Fields(el.Attrs["d"])
			// M x0 y0 C cx1 cy1 cx2 cy2 x3 y3
			for _, pairIdx := range []int{1, 4, 6, 8} {
				xVal, _ := strconv.Atoi(fields[pairIdx])
				yVal, _ := strconv.Atoi(fields[pairIdx+1])
				if xVal < 0 || xVal > viewW || yVal < 0 || yVal > viewH {
					t.Fatalf("Bezier point (%d,%d) in path %q falls outside viewBox 0..%d x 0..%d", xVal, yVal, el.Attrs["d"], viewW, viewH)
				}
			}
		}
	}

	// Verify exact bps formatting strings in rendered SVG.
	for _, wantPct := range []string{"100.00%", "primary 50.00%", "primary 33.33%", "contingent 0.50%", "0.01%"} {
		if !strings.Contains(svg, wantPct) {
			t.Fatalf("expected SVG to contain formatted bps label %q", wantPct)
		}
	}

	// Inspect edge group + path attributes to verify exact visual differentiation.
	var sawOwnershipSolid, sawFundedSolid, sawPendingDashed, sawBeneficiaryDotted, sawMuted bool
	for i, el := range elems {
		if el.Name != "g" {
			continue
		}
		cls := el.Attrs["class"]
		if !strings.HasPrefix(cls, "svg-edge ") {
			continue
		}
		var pathAttrs map[string]string
		for j := i + 1; j < len(elems); j++ {
			if elems[j].Name == "path" {
				pathAttrs = elems[j].Attrs
				break
			}
		}
		if pathAttrs == nil {
			t.Fatalf("edge group %q missing <path>", cls)
		}
		if !svgIntBezierRE.MatchString(pathAttrs["d"]) {
			t.Fatalf("edge %q path d=%q is not an integer cubic Bezier", cls, pathAttrs["d"])
		}
		switch cls {
		case "svg-edge edge-ownership":
			if pathAttrs["stroke-dasharray"] != "" {
				t.Fatalf("ownership edge must be solid (no stroke-dasharray), got %q", pathAttrs["stroke-dasharray"])
			}
			sawOwnershipSolid = true
		case "svg-edge edge-trust-funding-funded":
			if pathAttrs["stroke-dasharray"] != "" {
				t.Fatalf("funded trust_funding edge must be solid, got %q", pathAttrs["stroke-dasharray"])
			}
			if el.Attrs["data-funding-status"] != "funded" {
				t.Fatalf("expected data-funding-status=funded, got %q", el.Attrs["data-funding-status"])
			}
			sawFundedSolid = true
		case "svg-edge edge-trust-funding-pending":
			if pathAttrs["stroke-dasharray"] != "7,4" {
				t.Fatalf("pending trust_funding edge must be dashed (7,4), got %q", pathAttrs["stroke-dasharray"])
			}
			if el.Attrs["data-funding-status"] != "pending" {
				t.Fatalf("expected data-funding-status=pending, got %q", el.Attrs["data-funding-status"])
			}
			sawPendingDashed = true
		case "svg-edge edge-beneficiary":
			if pathAttrs["stroke-dasharray"] != "2,4" {
				t.Fatalf("beneficiary edge must be dotted (2,4), got %q", pathAttrs["stroke-dasharray"])
			}
			if pathAttrs["stroke-linecap"] != "round" {
				t.Fatalf("beneficiary edge should have stroke-linecap=round, got %q", pathAttrs["stroke-linecap"])
			}
			sawBeneficiaryDotted = true
		case "svg-edge edge-muted":
			if pathAttrs["stroke-width"] != "1" {
				t.Fatalf("muted edge expected stroke-width=1, got %q", pathAttrs["stroke-width"])
			}
			sawMuted = true
		}
	}

	if !sawOwnershipSolid || !sawFundedSolid || !sawPendingDashed || !sawBeneficiaryDotted || !sawMuted {
		t.Fatalf("missing expected edge styles: ownership=%v funded=%v pending=%v beneficiary=%v muted=%v",
			sawOwnershipSolid, sawFundedSolid, sawPendingDashed, sawBeneficiaryDotted, sawMuted)
	}
}

func TestHouseholdGraphSVGWorkedCase3ScopeRedaction(t *testing.T) {
	ctx := context.Background()
	hNormal := seedFullWorkedCase3Household(t, false)
	hReversed := seedFullWorkedCase3Household(t, true)

	scopeCases := []struct {
		scope              planning.ViewScope
		forbiddenCanaries  []string
		requiredSubstrings []string
	}{
		{
			scope: planning.ViewScopeFull,
			forbiddenCanaries: []string{
				"CANARY_CARD_SWIPE",
				"CANARY_FITID_999",
			},
			requiredSubstrings: []string{
				"Example Family Revocable Trust",
				"Primary Residence",
			},
		},
		{
			scope: planning.ViewScopeSpouse,
			forbiddenCanaries: []string{
				"CANARY_LOCAL_URI",
				"CANARY_CARD_SWIPE",
				"CANARY_FITID_999",
				"canary-fitid",
				"CANARY_ACCT_8842",
				"canary-acct-8842",
			},
			requiredSubstrings: []string{
				"Example Family Revocable Trust",
				"CANARY_POL_44210",
				"CANARY_CUSTODY_SAFE_LOCATION",
				"CANARY_ADVISOR_PRIVATE_NOTE",
			},
		},
		{
			scope: planning.ViewScopeCPA,
			forbiddenCanaries: []string{
				"CANARY_MED_POA",
				"med-poa-canary",
				"CANARY_LOCAL_URI",
				"CANARY_CARD_SWIPE",
				"CANARY_FITID_999",
				"CANARY_ACCT_8842",
				"7391",
				"CANARY-UTIL",
				"CANARY_BILL_NOTE",
				"CANARY_POL_44210",
				"CANARY_ADVISOR_PRIVATE_NOTE",
				"CANARY_ATTORNEY_PRIVATE_NOTE",
				"CANARY_INS_PRIVATE_NOTE",
				"CANARY_CUSTODY",
			},
			requiredSubstrings: []string{
				"Primary Residence",
			},
		},
		{
			scope: planning.ViewScopeEstateAttorney,
			forbiddenCanaries: []string{
				"CANARY_CARD_SWIPE",
				"CANARY_FITID_999",
				"CANARY_ACCT_8842",
				"7391",
				"CANARY-UTIL",
				"CANARY_BILL_NOTE",
				"CANARY_POL_44210",
				"CANARY_LOCAL_URI",
				"CANARY_ADVISOR_PRIVATE_NOTE",
				"CANARY_ATTORNEY_PRIVATE_NOTE",
				"CANARY_CUSTODY",
			},
			requiredSubstrings: []string{
				"CANARY_MED_POA_DIRECTIVE",
				"Example Family Revocable Trust",
			},
		},
		{
			scope: planning.ViewScopeInsuranceBroker,
			forbiddenCanaries: []string{
				"CANARY_POL_44210",
				"7391",
				"CANARY_ACCT_8842",
				"CANARY_FITID_999",
				"CANARY-UTIL",
				"CANARY_BILL_NOTE",
				"CANARY_LOCAL_URI",
				"CANARY_MED_POA",
				"CANARY_CARD_SWIPE",
				"CANARY_ADVISOR_PRIVATE_NOTE",
				"CANARY_INS_PRIVATE_NOTE",
				"CANARY_CUSTODY",
			},
			requiredSubstrings: []string{
				"Primary Residence",
			},
		},
		{
			scope: planning.ViewScopeExecutor,
			forbiddenCanaries: []string{
				"CANARY_CARD_SWIPE",
				"CANARY_FITID_999",
				"CANARY_LOCAL_URI",
				"CANARY_ADVISOR_PRIVATE_NOTE",
				"CANARY_ATTORNEY_PRIVATE_NOTE",
				"CANARY_INS_PRIVATE_NOTE",
				"CANARY_BILL_NOTE",
			},
			requiredSubstrings: []string{
				"Example Family Revocable Trust",
				"CANARY_MED_POA_DIRECTIVE",
				"CANARY_POL_44210",
				"CANARY_CUSTODY_SAFE_LOCATION",
				"7391",
				"https://CANARY-UTIL.example/pay",
			},
		},
	}

	var cpaSVGBaseline string
	for _, tc := range scopeCases {
		t.Run(string(tc.scope), func(t *testing.T) {
			req := planning.HouseholdGraphRequest{
				AsOf:      "2026-06-15",
				ViewScope: tc.scope,
			}
			g1, err := hNormal.HouseholdGraph(ctx, req)
			if err != nil {
				t.Fatalf("HouseholdGraph(%s): %v", tc.scope, err)
			}
			g2, err := hReversed.HouseholdGraph(ctx, req)
			if err != nil {
				t.Fatalf("HouseholdGraph(%s reversed): %v", tc.scope, err)
			}

			svg1, err := planning.RenderHouseholdGraphSVG(g1)
			if err != nil {
				t.Fatalf("RenderHouseholdGraphSVG(%s): %v", tc.scope, err)
			}
			svg2, err := planning.RenderHouseholdGraphSVG(g2)
			if err != nil {
				t.Fatalf("RenderHouseholdGraphSVG(%s reversed): %v", tc.scope, err)
			}
			assertValidSafeSVG(t, svg1)

			if svg1 != svg2 {
				t.Fatalf("scope %s SVG differs between normal and reversed insertion order", tc.scope)
			}
			for _, canary := range tc.forbiddenCanaries {
				if strings.Contains(svg1, canary) {
					t.Fatalf("scope %s SVG leaked forbidden canary %q", tc.scope, canary)
				}
			}
			for _, reqSub := range tc.requiredSubstrings {
				if !strings.Contains(svg1, reqSub) {
					t.Fatalf("scope %s SVG missing expected visible substring %q", tc.scope, reqSub)
				}
			}
			if tc.scope == planning.ViewScopeCPA {
				cpaSVGBaseline = svg1
			}
		})
	}

	// Zero-existence-oracle check: adding extra med_poa instruments & docs must yield byte-identical CPA SVG.
	for i := 1; i <= 2; i++ {
		id := "extra-med-poa-" + strconv.Itoa(i)
		if _, err := hNormal.SaveEstateInstrument(ctx, planning.SaveEstateInstrumentRequest{
			Payload: planning.EstateInstrument{
				ID:          id,
				Kind:        planning.EstateInstrumentMedPOA,
				SubjectRefs: []planning.AssetRef{"entity:alice"},
				Appointments: []planning.EstateAppointment{
					{Role: planning.EstateRoleAgent, EntityRef: "entity:bob", Priority: 1},
				},
			},
			EffectiveAt: "2025-04-01",
		}); err != nil {
			t.Fatalf("SaveEstateInstrument(%s): %v", id, err)
		}
		if _, err := hNormal.SaveDocumentRef(ctx, planning.SaveDocumentRefRequest{
			Payload: planning.DocumentRef{
				ID:            "doc-" + id,
				Kind:          planning.DocumentKindPOA,
				POAType:       planning.POATypeMedical,
				Title:         "CANARY_EXTRA_MED_POA_DOC_" + strconv.Itoa(i),
				URI:           "file:///Users/alice/vault/CANARY_EXTRA_" + strconv.Itoa(i) + ".pdf",
				SHA256:        graphTestSHA5,
				EffectiveDate: "2025-04-01",
				LinkedRefs:    []planning.AssetRef{"entity:alice"},
			},
			EffectiveAt: "2025-04-01",
		}); err != nil {
			t.Fatalf("SaveDocumentRef(%s): %v", id, err)
		}
	}

	gCPAAfter, err := hNormal.HouseholdGraph(ctx, planning.HouseholdGraphRequest{
		AsOf:      "2026-06-15",
		ViewScope: planning.ViewScopeCPA,
	})
	if err != nil {
		t.Fatalf("HouseholdGraph(cpa after extra med_poa): %v", err)
	}
	svgCPAAfter, err := planning.RenderHouseholdGraphSVG(gCPAAfter)
	if err != nil {
		t.Fatalf("RenderHouseholdGraphSVG(cpa after extra med_poa): %v", err)
	}
	if svgCPAAfter != cpaSVGBaseline {
		t.Fatalf("CPA SVG violated zero-existence-oracle invariant after adding excluded med_poa records")
	}
}

func TestHouseholdGraphSVGWorkedCase4XSSNegativeControl(t *testing.T) {
	payloadScript := `<script>alert(1)</script>`
	payloadAttr := `" onmouseover="x`
	payloadBreakout := `</svg><script>alert(2)</script>`
	payloadJSURI := `javascript:alert(3)`

	graph := planning.HouseholdGraphResult{
		SchemaVersion: planning.HouseholdGraphSchemaVersion,
		AsOf:          `2026-06-15 ` + payloadAttr,
		ScopeMeta:     planning.ScopeProjectionMeta{ViewScope: planning.ViewScopeEstateAttorney},
		Nodes: []planning.GraphNode{
			{
				ID:      "entity:xss-1",
				Kind:    planning.GraphNodeEntity,
				Subtype: payloadScript,
				Label:   payloadScript,
				Metadata: map[string]string{
					"evilKey_" + payloadAttr: payloadBreakout,
				},
			},
			{
				ID:      `instrument:" onmouseover="x`,
				Kind:    planning.GraphNodeEstateInstrument,
				Subtype: payloadAttr,
				Label:   payloadAttr,
				Metadata: map[string]string{
					"portal": payloadJSURI,
				},
			},
			{
				ID:      "property:xss-3",
				Kind:    planning.GraphNodeProperty,
				Subtype: payloadBreakout,
				Label:   payloadBreakout,
				Metadata: map[string]string{
					"ctrl": "Line1\x00\x07\r\nLine2",
				},
			},
			{
				ID:      "doc:xss-4",
				Kind:    planning.GraphNodeDocument,
				Subtype: payloadJSURI,
				Label:   payloadJSURI,
			},
		},
		Edges: []planning.GraphEdge{
			{
				Kind:       planning.GraphEdgeOwnership,
				FromNodeID: "entity:xss-1",
				ToNodeID:   "property:xss-3",
				Label:      payloadScript,
				Bps:        svgIntPtr(5000),
				Metadata:   map[string]string{"note": payloadAttr},
			},
			{
				Kind:       planning.GraphEdgeTrustFunding,
				FromNodeID: `instrument:" onmouseover="x`,
				ToNodeID:   "property:xss-3",
				Label:      "pending",
				Metadata:   map[string]string{"fundingStatus": "pending", "x": payloadBreakout},
			},
			{
				Kind:       planning.GraphEdgeDocumentProvenance,
				FromNodeID: "property:xss-3",
				ToNodeID:   "doc:xss-4",
				Label:      payloadJSURI,
			},
		},
		HealthFlags: []planning.GraphHealthFlag{
			{
				Code:     "xss_test",
				Severity: planning.GraphFlagSeverityAction,
				Category: planning.GraphFlagCategoryOwnership,
				NodeID:   "property:xss-3",
				Message:  payloadScript + " " + payloadAttr + " " + payloadBreakout + " " + payloadJSURI,
			},
		},
	}

	svg, err := planning.RenderHouseholdGraphSVG(graph)
	if err != nil {
		t.Fatalf("RenderHouseholdGraphSVG(XSS payloads): %v", err)
	}
	assertValidSafeSVG(t, svg)

	// Confirm raw unescaped payloads NEVER appear.
	for _, rawPayload := range []string{payloadScript, payloadAttr, payloadBreakout} {
		if strings.Contains(svg, rawPayload) {
			t.Fatalf("SVG contains raw unescaped XSS payload %q", rawPayload)
		}
	}

	// Confirm XML-escaped representations ARE present safely inside text/title content.
	for _, wantEscaped := range []string{
		"&lt;script&gt;alert(1)&lt;/script&gt;",
		"&#34; onmouseover=&#34;x",
		"&lt;/svg&gt;&lt;script&gt;alert(2)&lt;/script&gt;",
		"javascript:alert(3)",
	} {
		if !strings.Contains(svg, wantEscaped) {
			t.Fatalf("expected SVG to contain escaped payload %q", wantEscaped)
		}
	}

	// End-to-end Worked Case 4 check through HouseholdGraph -> RenderHouseholdGraphSVG.
	ctx := context.Background()
	h := graphNewHousehold(t)
	if _, err := h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
		Payload: planning.HouseholdEntity{
			ID:          "alice",
			Kind:        planning.HouseholdEntityPerson,
			DisplayName: "Alice " + payloadScript + " " + payloadAttr,
		},
		EffectiveAt: "2026-01-01",
	}); err != nil {
		t.Fatalf("SaveHouseholdEntity: %v", err)
	}
	if _, err := h.SaveDocumentRef(ctx, planning.SaveDocumentRefRequest{
		Payload: planning.DocumentRef{
			ID:            "deed-xss",
			Kind:          planning.DocumentKindDeed,
			Title:         payloadBreakout + " " + payloadJSURI,
			URI:           "file:///synthetic/deed-xss.pdf",
			SHA256:        graphTestSHA1,
			EffectiveDate: "2026-01-01",
			LinkedRefs:    []planning.AssetRef{"entity:alice"},
		},
		EffectiveAt: "2026-01-01",
	}); err != nil {
		t.Fatalf("SaveDocumentRef: %v", err)
	}
	if _, err := h.SaveAdvisorContact(ctx, planning.SaveAdvisorContactRequest{
		Payload: planning.AdvisorContact{
			ID:         "atty-xss",
			Role:       planning.AdvisorRoleEstateAttorney,
			Name:       payloadAttr,
			Firm:       payloadBreakout,
			LinkedRefs: []planning.AssetRef{"entity:alice"},
		},
		EffectiveAt: "2026-01-01",
	}); err != nil {
		t.Fatalf("SaveAdvisorContact: %v", err)
	}

	projected, err := h.HouseholdGraph(ctx, planning.HouseholdGraphRequest{
		AsOf:      "2026-06-15",
		ViewScope: planning.ViewScopeEstateAttorney,
	})
	if err != nil {
		t.Fatalf("HouseholdGraph(XSS): %v", err)
	}
	endToEndSVG, err := planning.RenderHouseholdGraphSVG(projected)
	if err != nil {
		t.Fatalf("RenderHouseholdGraphSVG(end-to-end XSS): %v", err)
	}
	assertValidSafeSVG(t, endToEndSVG)
	for _, rawPayload := range []string{payloadScript, payloadAttr, payloadBreakout} {
		if strings.Contains(endToEndSVG, rawPayload) {
			t.Fatalf("end-to-end SVG contains raw unescaped XSS payload %q", rawPayload)
		}
	}
}

func TestRenderHouseholdGraphSVGValidationErrors(t *testing.T) {
	cases := []struct {
		name    string
		graph   planning.HouseholdGraphResult
		wantPtr string
	}{
		{
			name:    "invalid schemaVersion",
			graph:   planning.HouseholdGraphResult{SchemaVersion: 99},
			wantPtr: "/schemaVersion",
		},
		{
			name:    "invalid viewScope",
			graph:   planning.HouseholdGraphResult{ScopeMeta: planning.ScopeProjectionMeta{ViewScope: "admin"}},
			wantPtr: "/scopeMeta/viewScope",
		},
		{
			name: "invalid node kind",
			graph: planning.HouseholdGraphResult{
				Nodes: []planning.GraphNode{{ID: "entity:a", Kind: "bogus"}},
			},
			wantPtr: "/nodes/0/kind",
		},
		{
			name: "empty node id",
			graph: planning.HouseholdGraphResult{
				Nodes: []planning.GraphNode{{ID: "", Kind: planning.GraphNodeEntity}},
			},
			wantPtr: "/nodes/0/id",
		},
		{
			name: "duplicate node id",
			graph: planning.HouseholdGraphResult{
				Nodes: []planning.GraphNode{
					{ID: "entity:a", Kind: planning.GraphNodeEntity},
					{ID: "entity:a", Kind: planning.GraphNodeEntity},
				},
			},
			wantPtr: "/nodes/1/id",
		},
		{
			name: "invalid edge kind",
			graph: planning.HouseholdGraphResult{
				Nodes: []planning.GraphNode{{ID: "entity:a", Kind: planning.GraphNodeEntity}},
				Edges: []planning.GraphEdge{{Kind: "bogus", FromNodeID: "entity:a", ToNodeID: "entity:a"}},
			},
			wantPtr: "/edges/0/kind",
		},
		{
			name: "dangling edge fromNodeId",
			graph: planning.HouseholdGraphResult{
				Nodes: []planning.GraphNode{{ID: "entity:a", Kind: planning.GraphNodeEntity}},
				Edges: []planning.GraphEdge{{Kind: planning.GraphEdgeOwnership, FromNodeID: "entity:missing", ToNodeID: "entity:a"}},
			},
			wantPtr: "/edges/0/fromNodeId",
		},
		{
			name: "dangling edge toNodeId",
			graph: planning.HouseholdGraphResult{
				Nodes: []planning.GraphNode{{ID: "entity:a", Kind: planning.GraphNodeEntity}},
				Edges: []planning.GraphEdge{{Kind: planning.GraphEdgeOwnership, FromNodeID: "entity:a", ToNodeID: "property:missing"}},
			},
			wantPtr: "/edges/0/toNodeId",
		},
		{
			name: "bps zero",
			graph: planning.HouseholdGraphResult{
				Nodes: []planning.GraphNode{
					{ID: "account:a", Kind: planning.GraphNodeAccount},
					{ID: "entity:b", Kind: planning.GraphNodeEntity},
				},
				Edges: []planning.GraphEdge{{Kind: planning.GraphEdgeBeneficiary, FromNodeID: "account:a", ToNodeID: "entity:b", Bps: svgIntPtr(0)}},
			},
			wantPtr: "/edges/0/bps",
		},
		{
			name: "bps above 10000",
			graph: planning.HouseholdGraphResult{
				Nodes: []planning.GraphNode{
					{ID: "account:a", Kind: planning.GraphNodeAccount},
					{ID: "entity:b", Kind: planning.GraphNodeEntity},
				},
				Edges: []planning.GraphEdge{{Kind: planning.GraphEdgeBeneficiary, FromNodeID: "account:a", ToNodeID: "entity:b", Bps: svgIntPtr(10001)}},
			},
			wantPtr: "/edges/0/bps",
		},
		{
			name: "invalid health flag severity",
			graph: planning.HouseholdGraphResult{
				Nodes:       []planning.GraphNode{{ID: "entity:a", Kind: planning.GraphNodeEntity}},
				HealthFlags: []planning.GraphHealthFlag{{Code: "x", Severity: "critical", NodeID: "entity:a"}},
			},
			wantPtr: "/healthFlags/0/severity",
		},
		{
			name: "invalid health flag category",
			graph: planning.HouseholdGraphResult{
				Nodes:       []planning.GraphNode{{ID: "entity:a", Kind: planning.GraphNodeEntity}},
				HealthFlags: []planning.GraphHealthFlag{{Code: "x", Severity: planning.GraphFlagSeverityInfo, Category: "bogus", NodeID: "entity:a"}},
			},
			wantPtr: "/healthFlags/0/category",
		},
		{
			name: "dangling health flag nodeId",
			graph: planning.HouseholdGraphResult{
				Nodes:       []planning.GraphNode{{ID: "entity:a", Kind: planning.GraphNodeEntity}},
				HealthFlags: []planning.GraphHealthFlag{{Code: "x", Severity: planning.GraphFlagSeverityAction, NodeID: "property:missing"}},
			},
			wantPtr: "/healthFlags/0/nodeId",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := planning.RenderHouseholdGraphSVG(tc.graph)
			assertGraphInvalidPointer(t, err, tc.wantPtr)
		})
	}
}
