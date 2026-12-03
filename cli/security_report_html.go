package cli

import (
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"fmt"
	"html/template"
	"io"
	"math"
	"strconv"

	"github.com/KameronKales/planfi-cli/planning"
)

//go:embed security_report_assets/report.html
var securityReportDocument string

//go:embed security_report_assets/report.js
var securityReportScript string

var securityReportTemplate = template.Must(template.New("security-report").Funcs(template.FuncMap{
	"balance": func(b planning.Balance) string {
		if v, ok := b.Value(); ok {
			return v.String() + " USD"
		}
		return "Unavailable"
	},
	"rate": func(value *float64) string {
		if value == nil {
			return "Unavailable"
		}
		return fmt.Sprintf("%.4f%%", 100**value)
	},
	"rateSort": func(value *float64) string {
		if value == nil {
			return ""
		}
		return strconv.FormatFloat(*value, 'g', -1, 64)
	},
	"magnitude": func(v planning.USD) float64 { return math.Abs(float64(v.Cents())) },
}).Parse(securityReportDocument))

func writeSecurityReport(w io.Writer, report planning.SecurityReportResult) error {
	digest := sha256.Sum256([]byte(securityReportScript))
	maximum := 1.0
	for _, position := range report.Rows {
		maximum = max(maximum, math.Abs(float64(position.Gain.Cents())))
	}
	return securityReportTemplate.Execute(w, struct {
		planning.SecurityReportResult
		Maximum float64
		Script  template.JS
		Hash    string
	}{report, maximum, template.JS(securityReportScript), base64.StdEncoding.EncodeToString(digest[:])})
}
