package planning

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
)

func ecbFixture(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("../examples/ecb-household-rates.xml")
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestECBRateSelection(t *testing.T) {
	source := ecbFixture(t)
	s := ECBRateSelection{Currencies: []string{"GBP", "USD", "EUR"}, From: "2026-01-08", Through: "2026-01-11"}
	all, err := s.Read(strings.NewReader(source))
	if err != nil || len(all) != 4 || all[0] != (StatementQuote{BaseCurrency: "EUR", QuoteCurrency: "GBP", Rate: "0.80", Date: "2026-01-08", Source: "ECB"}) || all[3].Date != "2026-01-09" {
		t.Fatal(all, err)
	}
	latest := ECBRateSelection{Currencies: []string{"GBP"}}
	q, err := latest.Read(strings.NewReader(source))
	if err != nil || len(q) != 1 || q[0].Rate != "0.75" || q[0].Date != "2026-01-09" {
		t.Fatal(q, err)
	}
	for _, invalid := range []ECBRateSelection{
		{}, {Currencies: []string{"EUR"}}, {Currencies: []string{"USD", "USD"}}, {Currencies: []string{"bad"}},
		{Currencies: []string{"GBP"}, From: "2026-01-08"}, {Currencies: []string{"GBP"}, Through: "2026-01-09"},
		{Currencies: []string{"GBP"}, From: "2026-01-10", Through: "2026-01-09"},
		{Currencies: []string{"GBP"}, From: "2026-01-10", Through: "2026-01-11"}, {Currencies: []string{"JPY"}},
	} {
		if rows, err := invalid.Read(strings.NewReader(source)); err == nil || len(rows) != 0 {
			t.Fatal(invalid, rows, err)
		}
	}
	for _, bad := range []string{
		source[:len(source)-8], source + "<extra/>", source + "junk", strings.Replace(source, "2026-01-09", "2026-02-32", 1),
		strings.Replace(source, "2026-01-09", "2026-01-08", 1), strings.Replace(source, `currency="GBP"`, `currency="USD"`, 1),
		strings.Replace(source, "0.75", "0.000", 1), strings.Replace(source, "0.75", "NaN", 1), strings.Replace(source, "0.75", "-0.75", 1),
		strings.Replace(source, "0.75", "1e-2", 1), strings.Replace(source, "0.75", "0.0000000000001", 1),
		strings.ReplaceAll(source, "http://www.ecb.int/vocabulary/2002-08-01/eurofxref", "urn:other"), "<html/>",
	} {
		if rows, err := s.Read(strings.NewReader(bad)); err == nil || len(rows) != 0 {
			t.Fatal("accepted invalid feed", rows)
		}
	}
}

type ecbTransport func(*http.Request) (*http.Response, error)

func (f ecbTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestECBRateFetch(t *testing.T) {
	s := ECBRateSelection{Currencies: []string{"USD"}}
	fixture := ecbFixture(t)
	for _, tc := range []struct {
		hist        bool
		code, count int
	}{{false, 200, 1}, {true, 200, 2}, {true, 503, 0}} {
		if tc.hist {
			s.From, s.Through = "2026-01-08", "2026-01-09"
		}
		client := &http.Client{Transport: ecbTransport(func(r *http.Request) (*http.Response, error) {
			name := "daily"
			if tc.hist {
				name = "hist"
			}
			want := fmt.Sprintf("https://www.ecb.europa.eu/stats/eurofxref/eurofxref-%s.xml", name)
			if r.Method != "GET" || r.URL.String() != want {
				t.Errorf("unexpected request %s %v", r.Method, r.URL)
			}
			return &http.Response{StatusCode: tc.code, Body: io.NopCloser(strings.NewReader(fixture))}, nil
		})}
		rows, err := s.Fetch(t.Context(), client)
		if (err == nil) != (tc.code == 200) || len(rows) != tc.count {
			t.Fatal(rows, err)
		}
	}
}
