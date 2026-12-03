package planning

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"
)

// ECBRateSelection selects original euro reference rates, expressed in units
// of each requested currency per EUR. With no range it selects the latest
// publication in the feed. An inclusive range returns only published dates.
type ECBRateSelection struct {
	Currencies []string
	From       string
	Through    string
}

func (s ECBRateSelection) validate() error {
	seen := map[string]bool{}
	for _, code := range s.Currencies {
		_, valid := nativeCurrencyPrecision(code)
		if !valid || seen[code] {
			return fmt.Errorf("invalid or repeated exchange-rate currency %q", code)
		}
		seen[code] = true
	}
	delete(seen, "EUR")
	if len(seen) == 0 {
		return errors.New("select at least one currency other than EUR")
	}
	if s.From == "" && s.Through == "" {
		return nil
	}
	if _, err := time.Parse(time.DateOnly, s.From); err != nil {
		return errors.New("supply both -from and -through as YYYY-MM-DD for historical rates")
	}
	if _, err := time.Parse(time.DateOnly, s.Through); err != nil || s.Through < s.From {
		return errors.New("supply a valid -through date on or after -from")
	}
	return nil
}

// Fetch retrieves the selected reference rates over HTTPS. It sends no
// household data to the provider. A nil client uses a 45-second timeout.
func (s ECBRateSelection) Fetch(ctx context.Context, client *http.Client) ([]StatementQuote, error) {
	if err := s.validate(); err != nil {
		return nil, err
	}
	name := "eurofxref-daily.xml"
	if s.From != "" {
		name = "eurofxref-hist.xml"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://www.ecb.europa.eu/stats/eurofxref/"+name, nil)
	if err != nil {
		return nil, err
	}
	if client == nil {
		client = &http.Client{Timeout: 45 * time.Second}
	}
	res, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch ECB reference rates: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("ECB reference-rate feed returned HTTP %d", res.StatusCode)
	}
	return s.Read(res.Body)
}

type ecbDay struct {
	Date  string `xml:"time,attr"`
	Rates []struct {
		Currency string `xml:"currency,attr"`
		Rate     string `xml:"rate,attr"`
	} `xml:"http://www.ecb.int/vocabulary/2002-08-01/eurofxref Cube"`
}

// Read validates an ECB reference-rate XML document before returning any
// observations. Preserve the published decimal strings for exact cross rates.
func (s ECBRateSelection) Read(input io.Reader) ([]StatementQuote, error) {
	if err := s.validate(); err != nil {
		return nil, err
	}
	const maxBytes = 32 << 20
	limit := &io.LimitedReader{R: input, N: maxBytes + 1}
	dec := xml.NewDecoder(limit)
	var feed struct {
		XMLName xml.Name `xml:"http://www.gesmes.org/xml/2002-08-01 Envelope"`
		Series  []struct {
			Days []ecbDay `xml:"http://www.ecb.int/vocabulary/2002-08-01/eurofxref Cube"`
		} `xml:"http://www.ecb.int/vocabulary/2002-08-01/eurofxref Cube"`
	}
	if err := dec.Decode(&feed); err != nil {
		return nil, fmt.Errorf("invalid ECB reference-rate XML: %w", err)
	}
	for {
		token, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		switch t := token.(type) {
		case xml.CharData:
			if strings.TrimSpace(string(t)) == "" {
				continue
			}
		case xml.Comment, xml.ProcInst:
			continue
		}
		return nil, errors.New("unexpected content after ECB reference-rate document")
	}
	if limit.N == 0 {
		return nil, errors.New("ECB feed exceeds 32 MiB")
	}
	if len(feed.Series) != 1 || len(feed.Series[0].Days) == 0 {
		return nil, errors.New("ECB feed must contain one dated series")
	}
	days := feed.Series[0].Days
	slices.SortFunc(days, func(a, b ecbDay) int { return strings.Compare(a.Date, b.Date) })
	for i, day := range days {
		if _, err := time.Parse(time.DateOnly, day.Date); err != nil || (i > 0 && days[i-1].Date == day.Date) {
			return nil, fmt.Errorf("invalid or duplicate ECB publication date %q", day.Date)
		}
	}
	if s.From == "" {
		days = days[len(days)-1:]
	}
	var result []StatementQuote
	for _, day := range days {
		if s.From != "" && (day.Date < s.From || day.Date > s.Through) {
			continue
		}
		observed := make(map[string]string, len(day.Rates))
		for _, r := range day.Rates {
			if _, ok := observed[r.Currency]; ok {
				return nil, fmt.Errorf("duplicate %s quote on %s", r.Currency, day.Date)
			}
			observed[r.Currency] = r.Rate
		}
		for _, code := range s.Currencies {
			if code == "EUR" {
				continue
			}
			raw, ok := observed[code]
			if !ok {
				return nil, fmt.Errorf("ECB has no %s quote on %s", code, day.Date)
			}
			if !statementDecimal.MatchString(raw) || strings.Trim(raw, "0.") == "" {
				return nil, fmt.Errorf("invalid ECB %s rate %q on %s", code, raw, day.Date)
			}
			result = append(result, StatementQuote{BaseCurrency: "EUR", QuoteCurrency: code, Rate: raw, Date: day.Date, Source: "ECB"})
		}
	}
	if len(result) == 0 {
		return nil, errors.New("no ECB publication in the selected range")
	}
	return result, nil
}
