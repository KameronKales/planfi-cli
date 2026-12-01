// Package rental validates short-term rental market observations supplied by a user.
package rental

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"regexp"
	"strings"
	"time"
)

type Record struct {
	MarketKey        string   `json:"marketKey,omitempty"`
	City             string   `json:"city"`
	State            string   `json:"state"`
	Category         string   `json:"category,omitempty"`
	PropertyTypeHint string   `json:"propertyTypeHint,omitempty"`
	Aliases          []string `json:"aliases,omitempty"`
	ADR              float64  `json:"adr"`
	Occupancy        float64  `json:"occupancy"`
	SeasonalityNote  string   `json:"seasonalityNote,omitempty"`
	Source           string   `json:"source"`
	SourceURL        string   `json:"sourceUrl,omitempty"`
	AsOf             string   `json:"asOf"`
	Confidence       string   `json:"confidence,omitempty"`
}

var nonSlug = regexp.MustCompile("[^a-z0-9]+")
var parenthetical = regexp.MustCompile(`\([^)]*\)`)

func Slug(s string) string {
	return strings.Trim(nonSlug.ReplaceAllString(strings.ToLower(parenthetical.ReplaceAllString(s, "")), "-"), "-")
}

const states = " AL AK AZ AR CA CO CT DE DC FL GA HI ID IL IN IA KS KY LA ME MD MA MI MN MS MO MT NE NV NH NJ NM NY NC ND OH OK OR PA RI SC SD TN TX UT VT VA WA WV WI WY "

func validDate(asOf string) bool {
	for _, layout := range []string{"2006", "2006-01", time.DateOnly} {
		if parsed, err := time.Parse(layout, asOf); err == nil && parsed.Year() > 0 {
			return true
		}
	}
	return false
}

// Decode accepts a complete, versioned snapshot. Omitted observations are never
// converted to zero; a reported zero occupancy remains a usable observation.
func Decode(raw []byte) ([]Record, error) {
	var input struct {
		SchemaVersion int `json:"schemaVersion"`
		Markets       []struct {
			Record
			Rate     *float64 `json:"adr"`
			Occupied *float64 `json:"occupancy"`
		} `json:"markets"`
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&input); err != nil {
		return nil, err
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return nil, errors.New("expected one rental market document")
	}
	if input.SchemaVersion != 1 || len(input.Markets) == 0 {
		return nil, errors.New("provide rental schemaVersion 1 and a nonempty markets array")
	}
	out := make([]Record, 0, len(input.Markets))
	seen := make(map[string]bool, len(input.Markets))
	for i, w := range input.Markets {
		r := w.Record
		r.City = strings.TrimSpace(r.City)
		r.State = strings.ToUpper(strings.TrimSpace(r.State))
		if Slug(r.City) == "" || len(r.State) != 2 || !strings.Contains(states, " "+r.State+" ") {
			return nil, fmt.Errorf("market %d needs a city and US state or DC abbreviation", i+1)
		}
		key := Slug(r.City) + "-" + strings.ToLower(r.State)
		if r.MarketKey != "" && r.MarketKey != key {
			return nil, fmt.Errorf("marketKey for %s, %s must be %s", r.City, r.State, key)
		}
		if seen[key] {
			return nil, fmt.Errorf("duplicate rental market %q", key)
		}
		seen[key] = true
		r.MarketKey = key
		if w.Rate == nil || *w.Rate < 0 || w.Occupied == nil || *w.Occupied < 0 || *w.Occupied > 1 {
			return nil, fmt.Errorf("%s needs nonnegative adr in USD and occupancy from 0 to 1", key)
		}
		r.ADR, r.Occupancy = *w.Rate, *w.Occupied
		r.Source = strings.TrimSpace(r.Source)
		if r.Source == "" || !validDate(r.AsOf) {
			return nil, fmt.Errorf("%s needs a source and asOf year, month or date", key)
		}
		if r.SourceURL != "" {
			u, err := url.Parse(r.SourceURL)
			if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil {
				return nil, fmt.Errorf("%s sourceUrl must be an HTTPS citation", key)
			}
		}
		switch r.Confidence {
		case "", "high", "medium", "low":
		default:
			return nil, fmt.Errorf("invalid confidence for %s", key)
		}
		if r.PropertyTypeHint == "" {
			switch r.Category {
			case "beach", "city", "suburban", "mountain":
				r.PropertyTypeHint = r.Category
			case "ski":
				r.PropertyTypeHint = "mountain"
			case "tourist":
				r.PropertyTypeHint = "city"
			case "desert":
				r.PropertyTypeHint = "suburban"
			}
		}
		switch r.PropertyTypeHint {
		case "", "city", "suburban", "beach", "mountain":
		default:
			return nil, fmt.Errorf("invalid propertyTypeHint for %s", key)
		}
		for _, alias := range r.Aliases {
			if Slug(alias) == "" {
				return nil, fmt.Errorf("empty alias in %s", key)
			}
		}
		out = append(out, r)
	}
	return out, nil
}
