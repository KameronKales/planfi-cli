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
	"strings"

	"github.com/KameronKales/planfi-cli/planning"
)

//go:embed security_report_assets/report.html
var securityReportDocument string

//go:embed security_report_assets/report.js
var securityReportScript string

var securityReportTemplate = template.Must(template.New("security-report").Funcs(template.FuncMap{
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
	"magnitude": func(v int64) float64 { return math.Abs(float64(v)) },
}).Parse(securityReportDocument))

type reportAmount struct {
	Amount string
	Minor  int64
}
type reportPosition struct {
	Symbol                        string
	Opening, Closing, Gain        reportAmount
	AnnualizedMoneyWeightedReturn *float64
	MoneyWeightedUnavailable      string
}
type securityDocument struct {
	From, Through, Currency, Unavailable       string
	Precision, SecurityCount                   int
	View                                       planning.SecurityReportView
	HouseholdGain, RemainingGain, FilteredGain string
	Rows                                       []reportPosition
	Maximum                                    float64
	Script                                     template.JS
	Hash                                       string
}

func (d *securityDocument) write(w io.Writer) error {
	digest := sha256.Sum256([]byte(securityReportScript))
	d.Script = template.JS(securityReportScript)
	d.Hash = base64.StdEncoding.EncodeToString(digest[:])
	d.Maximum = 1
	for _, r := range d.Rows {
		d.Maximum = max(d.Maximum, math.Abs(float64(r.Gain.Minor)))
	}
	return securityReportTemplate.Execute(w, d)
}

func writeSecurityReport(w io.Writer, r planning.SecurityReportResult) error {
	balance := func(b planning.Balance) string {
		if v, ok := b.Value(); ok {
			return v.String() + " USD"
		}
		return "Unavailable"
	}
	amount := func(m planning.USD) reportAmount { return reportAmount{m.String(), m.Cents()} }
	d := securityDocument{From: r.From, Through: r.Through, Currency: "USD", Precision: 2, View: r.View, SecurityCount: r.SecurityCount, Unavailable: r.Unavailable, HouseholdGain: balance(r.HouseholdGain), FilteredGain: balance(r.FilteredGain), RemainingGain: balance(r.RemainingGain)}
	for _, s := range r.Rows {
		d.Rows = append(d.Rows, reportPosition{s.Symbol, amount(s.Opening), amount(s.Closing), amount(s.Gain), s.AnnualizedMoneyWeightedReturn, s.MoneyWeightedUnavailable})
	}
	return d.write(w)
}

func writeCurrencySecurityReport(w io.Writer, r planning.CurrencySecurityReportResult) error {
	d := securityDocument{From: r.From, Through: r.Through, Currency: r.Currency, View: r.View, SecurityCount: r.SecurityCount, Unavailable: r.Unavailable}
	balance := func(v planning.CurrencyValue) string {
		if v.Value == nil {
			return "Unavailable"
		}
		_, fraction, _ := strings.Cut(v.Value.Amount, ".")
		d.Precision = len(fraction)
		return v.Value.Amount + " " + v.Value.Currency
	}
	d.HouseholdGain = balance(r.HouseholdGain)
	d.RemainingGain = balance(r.RemainingGain)
	d.FilteredGain = balance(r.FilteredGain)
	for _, s := range r.Rows {
		row := reportPosition{Symbol: s.Symbol, AnnualizedMoneyWeightedReturn: s.AnnualizedMoneyWeightedReturn, MoneyWeightedUnavailable: s.MoneyWeightedUnavailable}
		for _, field := range []struct {
			m    planning.CurrencyAmount
			dest *reportAmount
		}{{s.Opening, &row.Opening}, {s.Closing, &row.Closing}, {s.Gain, &row.Gain}} {
			minor, err := field.m.MinorUnits()
			if err != nil {
				return err
			}
			*field.dest = reportAmount{field.m.Amount, minor}
		}
		d.Rows = append(d.Rows, row)
	}
	return d.write(w)
}
