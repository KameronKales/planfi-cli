package budget

import (
	"context"
	"errors"
	"strings"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

// MerchantRule assigns new purchases by imported payee, optionally limited to a destination.
type MerchantRule struct {
	ID            string `json:"id"`
	PayeeContains string `json:"payeeContains"`
	Category      string `json:"category"`
	Destination   string `json:"destination,omitempty"`
	Disabled      bool   `json:"disabled,omitempty"`
	Revision      string `json:"revision,omitempty"`
}

func normalizedPayee(text string) string {
	return strings.ToLower(strings.Join(strings.Fields(text), " "))
}

func (r MerchantRule) Matches(destination, payee string) bool {
	return !r.Disabled && (r.Destination == "" || r.Destination == destination) &&
		strings.Contains(normalizedPayee(payee), normalizedPayee(r.PayeeContains))
}

func SaveMerchantRule(ctx context.Context, tx storage.Writer, r MerchantRule) (MerchantRule, error) {
	if !ValidEnvelopeID(r.ID) || !ValidEnvelopeID(r.Category) {
		return MerchantRule{}, contractjson.Invalid(errors.New("provide lowercase IDs for the rule and category"))
	}
	r.PayeeContains = strings.TrimSpace(r.PayeeContains)
	if r.PayeeContains == "" || len(r.PayeeContains) > 160 {
		return MerchantRule{}, contractjson.At("payeeContains", errors.New("provide a merchant substring of 1 to 160 bytes"))
	}
	if strings.TrimSpace(r.Destination) != r.Destination {
		return MerchantRule{}, contractjson.At("destination", errors.New("use the exact destination without surrounding whitespace"))
	}
	previous := r.Revision
	r.Revision = ""
	revision, err := (store{tx}).save(ctx, "@merchant-rule/"+r.ID, previous, r)
	r.Revision = revision
	return r, err
}
