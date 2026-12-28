package packethtml_test

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/internal/packethtml"
	"github.com/KameronKales/planfi-cli/planning"
)

const strictCSP = `default-src 'none'; style-src 'unsafe-inline'; script-src 'none'; img-src 'none'; connect-src 'none'; font-src 'none'; base-uri 'none'; form-action 'none'`

func TestRenderContinuityDeterminismAndValidation(t *testing.T) {
	ctx := context.Background()
	h, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatalf("WithStore: %v", err)
	}
	t.Cleanup(func() { _ = h.Close() })

	if _, err := h.SaveDocumentRef(ctx, planning.SaveDocumentRefRequest{
		EffectiveAt: "2026-01-01",
		Payload: planning.DocumentRef{
			ID:            "will-1",
			Kind:          planning.DocumentKindWill,
			Title:         "Household Will",
			URI:           "file:///private/vault/CANARY_SECRET_URI.pdf",
			SHA256:        strings.Repeat("a", 64),
			EffectiveDate: "2026-01-01",
		},
	}); err != nil {
		t.Fatalf("SaveDocumentRef: %v", err)
	}

	pkt, err := h.BuildContinuityPacket(ctx, planning.ContinuityPacketRequest{
		AsOf: "2026-06-15",
	})
	if err != nil {
		t.Fatalf("BuildContinuityPacket: %v", err)
	}

	var buf1, buf2 bytes.Buffer
	if err := packethtml.RenderContinuity(&buf1, pkt, "v1.2.3"); err != nil {
		t.Fatalf("RenderContinuity #1: %v", err)
	}
	if err := packethtml.RenderContinuity(&buf2, pkt, "v1.2.3"); err != nil {
		t.Fatalf("RenderContinuity #2: %v", err)
	}
	if !bytes.Equal(buf1.Bytes(), buf2.Bytes()) {
		t.Fatal("RenderContinuity output is not byte-identical across repeat renders")
	}

	htmlStr := buf1.String()
	if !strings.Contains(htmlStr, strictCSP) {
		t.Error("continuity HTML missing strict CSP meta header")
	}
	if !strings.Contains(htmlStr, "PlanFi v1.2.3") {
		t.Error("continuity HTML missing explicit engineVersion")
	}
	if strings.Contains(htmlStr, "CANARY_SECRET_URI") {
		t.Error("continuity HTML leaked redacted local document URI under executor scope")
	}
	if strings.Contains(strings.ToLower(htmlStr), "<script") {
		t.Error("continuity HTML contains forbidden <script tag")
	}

	// Explicit engineVersion controls output deterministically and escapes HTML.
	var xssBuf bytes.Buffer
	if err := packethtml.RenderContinuity(&xssBuf, pkt, "v1.2.3 <script>alert(1)</script>"); err != nil {
		t.Fatalf("RenderContinuity(xss version): %v", err)
	}
	if strings.Contains(xssBuf.String(), "<script>alert(1)</script>") {
		t.Error("RenderContinuity failed to escape engineVersion")
	}
	if !strings.Contains(xssBuf.String(), "&lt;script&gt;alert(1)&lt;/script&gt;") {
		t.Error("RenderContinuity missing escaped engineVersion")
	}

	// Nil writer and forged executor-scope URI fail closed.
	if err := packethtml.RenderContinuity(nil, pkt, "v1.2.3"); err == nil {
		t.Fatal("expected error for nil writer")
	}
	forged := pkt
	forged.Documents = append([]planning.ContinuityDocumentEntry(nil), pkt.Documents...)
	if len(forged.Documents) > 0 {
		forged.Documents[0].URI = "file:///forged/uri.pdf"
		var forgedBuf bytes.Buffer
		if err := packethtml.RenderContinuity(&forgedBuf, forged, "v1.2.3"); err == nil {
			t.Fatal("expected RenderContinuity to fail closed on forged URI under executor scope")
		}
	}
}

func TestRenderSpouseDeterminismAndFinancialParity(t *testing.T) {
	ctx := context.Background()
	h, err := planning.WithStore(memory.New())
	if err != nil {
		t.Fatalf("WithStore: %v", err)
	}
	t.Cleanup(func() { _ = h.Close() })

	if _, err := h.SetOpeningCash(ctx, "2026-05-01", planning.USDFromCents(1_250_000), ""); err != nil {
		t.Fatalf("SetOpeningCash: %v", err)
	}
	zero := planning.USDFromCents(0)
	if _, err := h.SaveOtherAsset(ctx, planning.SaveOtherAssetRequest{
		EffectiveAt: "2026-01-01",
		Payload: planning.OtherAsset{
			ID:           "car",
			Kind:         planning.OtherAssetVehicle,
			Name:         "Family Sedan",
			ValuationUSD: &zero,
			ValuedAsOf:   "2026-05-01",
		},
	}); err != nil {
		t.Fatalf("SaveOtherAsset: %v", err)
	}
	if _, err := h.SaveRealEstateProperty(ctx, planning.SaveRealEstatePropertyRequest{
		Property: planning.RealEstateProperty{
			ID:                        "home",
			Name:                      "Primary Residence",
			Kind:                      "primary_residence",
			Owner:                     "Alice",
			PurchaseDate:              "2020-05-01",
			PrimaryResidenceStartDate: "2020-05-01",
			PrimaryResidenceEndDate:   "2030-05-01",
			PurchasePrice:             planning.USDFromCents(40_000_000),
		},
	}); err != nil {
		t.Fatalf("SaveRealEstateProperty: %v", err)
	}

	pkt, err := h.BuildSpousePacket(ctx, planning.SpousePacketRequest{
		AsOf: "2026-06-15",
	})
	if err != nil {
		t.Fatalf("BuildSpousePacket: %v", err)
	}

	var buf1, buf2 bytes.Buffer
	if err := packethtml.RenderSpouse(&buf1, pkt, "v1.2.3"); err != nil {
		t.Fatalf("RenderSpouse #1: %v", err)
	}
	if err := packethtml.RenderSpouse(&buf2, pkt, "v1.2.3"); err != nil {
		t.Fatalf("RenderSpouse #2: %v", err)
	}
	if !bytes.Equal(buf1.Bytes(), buf2.Bytes()) {
		t.Fatal("RenderSpouse output is not byte-identical across repeat renders")
	}

	htmlStr := buf1.String()
	if !strings.Contains(htmlStr, strictCSP) {
		t.Error("spouse HTML missing strict CSP meta header")
	}
	if !strings.Contains(htmlStr, "PlanFi v1.2.3") {
		t.Error("spouse HTML missing explicit engineVersion")
	}
	// Exact known $0.00 and Unavailable net worth both survive rendering (INV-0006-05).
	if !strings.Contains(htmlStr, "$0.00") {
		t.Error("spouse HTML missing literal $0.00 for known-zero vehicle")
	}
	if !strings.Contains(htmlStr, "Unavailable") {
		t.Error("spouse HTML missing Unavailable for unvalued primary residence / net worth")
	}
	if !strings.Contains(htmlStr, "$12,500.00") {
		t.Error("spouse HTML missing exact cash balance $12,500.00")
	}

	// Explicit engineVersion controls output deterministically and escapes HTML.
	var xssBuf bytes.Buffer
	if err := packethtml.RenderSpouse(&xssBuf, pkt, "v1.2.3 <script>alert(1)</script>"); err != nil {
		t.Fatalf("RenderSpouse(xss version): %v", err)
	}
	if strings.Contains(xssBuf.String(), "<script>alert(1)</script>") {
		t.Error("RenderSpouse failed to escape engineVersion")
	}
	if !strings.Contains(xssBuf.String(), "PlanFi v1.2.3 &lt;script&gt;alert(1)&lt;/script&gt;") {
		t.Error("RenderSpouse missing escaped engineVersion")
	}

	// Empty engineVersion preserves legacy footer format verbatim.
	var emptyVerBuf bytes.Buffer
	if err := packethtml.RenderSpouse(&emptyVerBuf, pkt, ""); err != nil {
		t.Fatalf("RenderSpouse(empty version): %v", err)
	}
	if !strings.Contains(emptyVerBuf.String(), "Generated offline by PlanFi with zero scripts") {
		t.Error("RenderSpouse with empty engineVersion altered legacy footer wording")
	}

	if err := packethtml.RenderSpouse(nil, pkt, "v1.2.3"); err == nil {
		t.Fatal("expected error for nil writer")
	}
}
