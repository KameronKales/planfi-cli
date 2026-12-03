package cli

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"html"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/planning"
)

func TestSecurityReportStandaloneDocument(t *testing.T) {
	row := planning.SecurityContribution{Symbol: "R&D <Class A>", Closing: planning.USDFromCents(9007199254740993), Gain: planning.USDFromCents(1), MoneyWeightedUnavailable: "no starting capital"}
	r := planning.SecurityReportResult{Rows: []planning.SecurityContribution{row}, FilteredGain: planning.KnownBalance(row.Gain)}
	var b bytes.Buffer
	if err := writeSecurityReport(&b, r); err != nil {
		t.Fatal(err)
	}
	source := b.String()
	for _, required := range []string{`data-closing="9007199254740993"`, "R&amp;D &lt;Class A&gt;", "0.01 USD", "no starting capital", "default-src 'none'", "form-action 'none'"} {
		if !strings.Contains(source, required) {
			t.Error("missing", required)
		}
	}
	before, js, ok := strings.Cut(source, "<script>")
	if !ok {
		t.Fatal("missing offline controls")
	}
	js, _, ok = strings.Cut(js, "</script>")
	digest := sha256.Sum256([]byte(js))
	if !ok || !strings.Contains(html.UnescapeString(before), "script-src 'sha256-"+base64.StdEncoding.EncodeToString(digest[:])+"'") {
		t.Fatal("embedded controls do not match the document policy")
	}
	if strings.Contains(source, row.Symbol) || strings.Contains(source, "<script src=") {
		t.Fatal("report interpolated a symbol as markup or added an external script")
	}
	r.Unavailable = "supply both dated marks"
	r.FilteredGain = planning.Balance{}
	b.Reset()
	if err := writeSecurityReport(&b, r); err != nil || strings.Contains(b.String(), `id="positions"`) || !strings.Contains(b.String(), "supply both dated marks") || !strings.Contains(b.String(), `id="subtotal">Unavailable`) {
		t.Fatal(err)
	}
}
