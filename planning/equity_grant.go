package planning

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

const (
	equityGrantCollection         = "equitygrant"
	equityGrantCurrentCollection  = "v1/equitygrant"
	equityGrantRevisionCollection = "v1/equitygrant_rev"
)

var equitySlugRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

// EquityVestTranche is one scheduled vesting tranche on an employer equity grant.
type EquityVestTranche struct {
	ID       string        `json:"id"`
	VestDate string        `json:"vestDate"`
	Shares   ShareQuantity `json:"shares"`
}

func (t *EquityVestTranche) UnmarshalJSON(raw []byte) error {
	type wire EquityVestTranche
	return contractjson.Object(raw, (*wire)(t))
}

// EquityGrant records an employer equity compensation grant (RSU, ISO, or ESPP).
type EquityGrant struct {
	ID              string              `json:"id"`
	Kind            string              `json:"kind"`
	Symbol          string              `json:"symbol"`
	Owner           string              `json:"owner"`
	Employer        string              `json:"employer,omitempty"`
	GrantDate       string              `json:"grantDate"`
	TotalShares     ShareQuantity       `json:"totalShares"`
	Archived        bool                `json:"archived,omitempty"`
	VestingSchedule []EquityVestTranche `json:"vestingSchedule,omitempty"`
	StrikePrice     *UnitPrice          `json:"strikePrice,omitempty"`
	ExpirationDate  string              `json:"expirationDate,omitempty"`
	PurchaseDate    string              `json:"purchaseDate,omitempty"`
	OfferingFMV     *UnitPrice          `json:"offeringFmv,omitempty"`
	PurchaseFMV     *UnitPrice          `json:"purchaseFmv,omitempty"`
	PurchasePrice   *UnitPrice          `json:"purchasePrice,omitempty"`
	DiscountBps     *int                `json:"discountBps,omitempty"`
	Lookback        *bool               `json:"lookback,omitempty"`
}

func (g *EquityGrant) UnmarshalJSON(raw []byte) error {
	type wire EquityGrant
	return contractjson.Object(raw, (*wire)(g))
}

// SaveEquityGrantRequest creates or updates an equity grant with optimistic revision locking.
// An empty revision creates a new grant at revision "1"; a non-empty revision must match the stored revision.
type SaveEquityGrantRequest struct {
	Grant    EquityGrant `json:"grant"`
	Revision Revision    `json:"revision,omitempty"`
}

func (q *SaveEquityGrantRequest) UnmarshalJSON(raw []byte) error {
	type wire SaveEquityGrantRequest
	return contractjson.Object(raw, (*wire)(q))
}

// EquityGrantRecord pairs a stored equity grant with its monotonic revision.
type EquityGrantRecord struct {
	Grant    EquityGrant `json:"grant"`
	Revision Revision    `json:"revision"`
}

func (r *EquityGrantRecord) UnmarshalJSON(raw []byte) error {
	type wire EquityGrantRecord
	return contractjson.Object(raw, (*wire)(r))
}

// EquityGrantFilter filters saved equity grants returned by ListEquityGrants.
type EquityGrantFilter struct {
	Owner           string `json:"owner,omitempty"`
	Symbol          string `json:"symbol,omitempty"`
	Kind            string `json:"kind,omitempty"`
	IncludeArchived bool   `json:"includeArchived,omitempty"`
}

func (f *EquityGrantFilter) UnmarshalJSON(raw []byte) error {
	type wire EquityGrantFilter
	return contractjson.Object(raw, (*wire)(f))
}

type equityGrantStoredRecord struct {
	Revision int64  `json:"revision"`
	Document string `json:"grant_json"`
}

func validEquityGrantKind(kind string) bool {
	switch kind {
	case "rsu", "iso", "espp":
		return true
	default:
		return false
	}
}

func (q ShareQuantity) isValidPositive() bool {
	return q.micros >= 0 && q.micros < sharesPerUnit && (q.whole > 0 || (q.whole == 0 && q.micros > 0))
}

func unitPriceRat(p UnitPrice) (*big.Rat, error) {
	s := p.String()
	if !decimalPrice.MatchString(s) {
		return nil, errors.New("unit price must be a decimal USD amount")
	}
	r, ok := new(big.Rat).SetString(s)
	if !ok {
		return nil, errors.New("unit price must be a decimal USD amount")
	}
	return r, nil
}

func cloneUnitPricePtr(p *UnitPrice) *UnitPrice {
	if p == nil {
		return nil
	}
	cp := *p
	return &cp
}

func cloneIntPtr(p *int) *int {
	if p == nil {
		return nil
	}
	cp := *p
	return &cp
}

func cloneBoolPtr(p *bool) *bool {
	if p == nil {
		return nil
	}
	cp := *p
	return &cp
}

func normalizeEquityText(raw string, required bool, maxRunes int) (string, error) {
	if !utf8.ValidString(raw) || strings.IndexFunc(raw, unicode.IsControl) >= 0 {
		return "", errors.New("supply valid UTF-8 text without control characters")
	}
	trimmed := strings.TrimSpace(raw)
	if required && trimmed == "" {
		return "", errors.New("supply a nonempty value")
	}
	if utf8.RuneCountInString(trimmed) > maxRunes {
		return "", fmt.Errorf("must be at most %d characters", maxRunes)
	}
	return trimmed, nil
}

func normalizeAndValidateEquityGrant(g EquityGrant) (EquityGrant, error) {
	if !equitySlugRe.MatchString(g.ID) {
		return EquityGrant{}, contractjson.At("id", errors.New("id must match ^[a-z0-9][a-z0-9._-]{0,63}$"))
	}
	if !validEquityGrantKind(g.Kind) {
		return EquityGrant{}, contractjson.At("kind", errors.New("kind must be rsu, iso, or espp"))
	}
	if !utf8.ValidString(g.Symbol) || strings.IndexFunc(g.Symbol, unicode.IsControl) >= 0 {
		return EquityGrant{}, contractjson.At("symbol", errors.New("symbol must be valid UTF-8 without control characters"))
	}
	symbol := strings.ToUpper(strings.TrimSpace(g.Symbol))
	if symbol == "" || utf8.RuneCountInString(symbol) > 32 || strings.IndexFunc(symbol, unicode.IsSpace) >= 0 {
		return EquityGrant{}, contractjson.At("symbol", errors.New("symbol must contain 1..32 non-whitespace characters"))
	}
	owner, err := normalizeEquityText(g.Owner, true, 120)
	if err != nil {
		return EquityGrant{}, contractjson.At("owner", err)
	}
	employer, err := normalizeEquityText(g.Employer, false, 120)
	if err != nil {
		return EquityGrant{}, contractjson.At("employer", err)
	}
	if _, err := parseStrictISODate(g.GrantDate); err != nil {
		return EquityGrant{}, contractjson.At("grantDate", err)
	}
	if !g.TotalShares.isValidPositive() {
		return EquityGrant{}, contractjson.At("totalShares", errors.New("totalShares must be greater than zero"))
	}

	out := EquityGrant{
		ID:             g.ID,
		Kind:           g.Kind,
		Symbol:         symbol,
		Owner:          owner,
		Employer:       employer,
		GrantDate:      g.GrantDate,
		TotalShares:    g.TotalShares,
		Archived:       g.Archived,
		StrikePrice:    cloneUnitPricePtr(g.StrikePrice),
		ExpirationDate: g.ExpirationDate,
		PurchaseDate:   g.PurchaseDate,
		OfferingFMV:    cloneUnitPricePtr(g.OfferingFMV),
		PurchaseFMV:    cloneUnitPricePtr(g.PurchaseFMV),
		PurchasePrice:  cloneUnitPricePtr(g.PurchasePrice),
		DiscountBps:    cloneIntPtr(g.DiscountBps),
		Lookback:       cloneBoolPtr(g.Lookback),
	}

	switch g.Kind {
	case "rsu":
		if len(g.VestingSchedule) == 0 {
			return EquityGrant{}, contractjson.At("vestingSchedule", errors.New("vestingSchedule is required and must be non-empty for rsu grants"))
		}
		if g.StrikePrice != nil {
			return EquityGrant{}, contractjson.At("strikePrice", errors.New("strikePrice is only allowed for iso grants"))
		}
		if g.ExpirationDate != "" {
			return EquityGrant{}, contractjson.At("expirationDate", errors.New("expirationDate is only allowed for iso grants"))
		}
		if err := rejectESPPFields(g); err != nil {
			return EquityGrant{}, err
		}
	case "iso":
		if g.StrikePrice == nil {
			return EquityGrant{}, contractjson.At("strikePrice", errors.New("strikePrice is required for iso grants"))
		}
		strikeRat, err := unitPriceRat(*g.StrikePrice)
		if err != nil || strikeRat.Sign() <= 0 {
			return EquityGrant{}, contractjson.At("strikePrice", errors.New("strikePrice must be greater than zero"))
		}
		if g.ExpirationDate != "" {
			if _, err := parseStrictISODate(g.ExpirationDate); err != nil {
				return EquityGrant{}, contractjson.At("expirationDate", err)
			}
			if g.ExpirationDate <= g.GrantDate {
				return EquityGrant{}, contractjson.At("expirationDate", errors.New("expirationDate must be after grantDate"))
			}
		}
		if err := rejectESPPFields(g); err != nil {
			return EquityGrant{}, err
		}
	case "espp":
		if g.VestingSchedule != nil {
			return EquityGrant{}, contractjson.At("vestingSchedule", errors.New("vestingSchedule is not allowed for espp grants"))
		}
		if g.StrikePrice != nil {
			return EquityGrant{}, contractjson.At("strikePrice", errors.New("strikePrice is only allowed for iso grants"))
		}
		if g.ExpirationDate != "" {
			return EquityGrant{}, contractjson.At("expirationDate", errors.New("expirationDate is only allowed for iso grants"))
		}
		if g.PurchaseDate == "" {
			return EquityGrant{}, contractjson.At("purchaseDate", errors.New("purchaseDate is required for espp grants"))
		}
		if _, err := parseStrictISODate(g.PurchaseDate); err != nil {
			return EquityGrant{}, contractjson.At("purchaseDate", err)
		}
		if g.PurchaseDate < g.GrantDate {
			return EquityGrant{}, contractjson.At("purchaseDate", errors.New("purchaseDate cannot precede grantDate"))
		}
		if g.OfferingFMV == nil {
			return EquityGrant{}, contractjson.At("offeringFmv", errors.New("offeringFmv is required for espp grants"))
		}
		offeringRat, err := unitPriceRat(*g.OfferingFMV)
		if err != nil || offeringRat.Sign() <= 0 {
			return EquityGrant{}, contractjson.At("offeringFmv", errors.New("offeringFmv must be greater than zero"))
		}
		if g.PurchaseFMV == nil {
			return EquityGrant{}, contractjson.At("purchaseFmv", errors.New("purchaseFmv is required for espp grants"))
		}
		purchaseFMVRat, err := unitPriceRat(*g.PurchaseFMV)
		if err != nil || purchaseFMVRat.Sign() <= 0 {
			return EquityGrant{}, contractjson.At("purchaseFmv", errors.New("purchaseFmv must be greater than zero"))
		}
		if g.PurchasePrice == nil {
			return EquityGrant{}, contractjson.At("purchasePrice", errors.New("purchasePrice is required for espp grants"))
		}
		purchasePriceRat, err := unitPriceRat(*g.PurchasePrice)
		if err != nil || purchasePriceRat.Sign() <= 0 {
			return EquityGrant{}, contractjson.At("purchasePrice", errors.New("purchasePrice must be greater than zero"))
		}
		if purchasePriceRat.Cmp(purchaseFMVRat) > 0 {
			return EquityGrant{}, contractjson.At("purchasePrice", errors.New("purchasePrice cannot exceed purchaseFmv"))
		}
		if g.DiscountBps == nil {
			return EquityGrant{}, contractjson.At("discountBps", errors.New("discountBps is required for espp grants"))
		}
		if *g.DiscountBps < 0 || *g.DiscountBps > 1500 {
			return EquityGrant{}, contractjson.At("discountBps", errors.New("discountBps must be between 0 and 1500 (IRC section 423(b)(6))"))
		}
		if g.Lookback == nil {
			return EquityGrant{}, contractjson.At("lookback", errors.New("lookback is required for espp grants"))
		}
	}

	if len(g.VestingSchedule) > 0 {
		out.VestingSchedule = slices.Clone(g.VestingSchedule)
		seenIDs := make(map[string]bool, len(out.VestingSchedule))
		sumUnits := new(big.Int)
		prevDate := ""
		for i, tr := range out.VestingSchedule {
			if !equitySlugRe.MatchString(tr.ID) {
				return EquityGrant{}, atItem("vestingSchedule", i, contractjson.At("id", errors.New("tranche id must match ^[a-z0-9][a-z0-9._-]{0,63}$")))
			}
			if seenIDs[tr.ID] {
				return EquityGrant{}, atItem("vestingSchedule", i, contractjson.At("id", errors.New("duplicate vesting tranche ID")))
			}
			seenIDs[tr.ID] = true
			if _, err := parseStrictISODate(tr.VestDate); err != nil {
				return EquityGrant{}, atItem("vestingSchedule", i, contractjson.At("vestDate", err))
			}
			if tr.VestDate < g.GrantDate {
				return EquityGrant{}, atItem("vestingSchedule", i, contractjson.At("vestDate", errors.New("vestDate cannot precede grantDate")))
			}
			if prevDate != "" && tr.VestDate < prevDate {
				return EquityGrant{}, atItem("vestingSchedule", i, contractjson.At("vestDate", errors.New("vestingSchedule dates must be non-decreasing")))
			}
			prevDate = tr.VestDate
			if !tr.Shares.isValidPositive() {
				return EquityGrant{}, atItem("vestingSchedule", i, contractjson.At("shares", errors.New("tranche shares must be greater than zero")))
			}
			sumUnits.Add(sumUnits, tr.Shares.units())
		}
		if sumUnits.Cmp(g.TotalShares.units()) > 0 {
			return EquityGrant{}, contractjson.At("vestingSchedule", errors.New("sum of vesting tranche shares cannot exceed totalShares"))
		}
	}

	return out, nil
}

func rejectESPPFields(g EquityGrant) error {
	if g.PurchaseDate != "" {
		return contractjson.At("purchaseDate", errors.New("purchaseDate is only allowed for espp grants"))
	}
	if g.OfferingFMV != nil {
		return contractjson.At("offeringFmv", errors.New("offeringFmv is only allowed for espp grants"))
	}
	if g.PurchaseFMV != nil {
		return contractjson.At("purchaseFmv", errors.New("purchaseFmv is only allowed for espp grants"))
	}
	if g.PurchasePrice != nil {
		return contractjson.At("purchasePrice", errors.New("purchasePrice is only allowed for espp grants"))
	}
	if g.DiscountBps != nil {
		return contractjson.At("discountBps", errors.New("discountBps is only allowed for espp grants"))
	}
	if g.Lookback != nil {
		return contractjson.At("lookback", errors.New("lookback is only allowed for espp grants"))
	}
	return nil
}

func (r equityGrantStoredRecord) decode(id string) (EquityGrantRecord, error) {
	if r.Revision <= 0 {
		return EquityGrantRecord{}, errors.New("invalid stored equity grant revision")
	}
	var grant EquityGrant
	if err := json.Unmarshal([]byte(r.Document), &grant); err != nil {
		return EquityGrantRecord{}, err
	}
	if grant.ID != id {
		return EquityGrantRecord{}, errors.New("invalid stored equity grant identity")
	}
	normalized, err := normalizeAndValidateEquityGrant(grant)
	if err != nil {
		return EquityGrantRecord{}, err
	}
	return EquityGrantRecord{Grant: normalized, Revision: RevisionFromInt64(r.Revision)}, nil
}

func readEquityGrant(tx household.Reader, id string) (EquityGrantRecord, error) {
	rec, err := storage.Get[equityGrantStoredRecord](tx, storage.K(equityGrantCollection, id))
	if err != nil {
		if errors.Is(err, household.ErrNotFound) {
			return EquityGrantRecord{}, fmt.Errorf("equity grant %q: %w", id, household.ErrNotFound)
		}
		return EquityGrantRecord{}, err
	}
	return rec.decode(id)
}

func (f EquityGrantFilter) matches(g EquityGrant) bool {
	if g.Archived && !f.IncludeArchived {
		return false
	}
	if f.Owner != "" && !strings.EqualFold(g.Owner, f.Owner) {
		return false
	}
	if f.Symbol != "" && !strings.EqualFold(g.Symbol, f.Symbol) {
		return false
	}
	if f.Kind != "" && g.Kind != f.Kind {
		return false
	}
	return true
}

// SaveEquityGrant creates or updates a household equity grant using optimistic revision locking.
// Archived grants cannot be edited via SaveEquityGrant.
func (h *Household) SaveEquityGrant(ctx context.Context, req SaveEquityGrantRequest) (EquityGrantRecord, error) {
	if err := validateCreateOrEditCounterRevision("revision", req.Revision); err != nil {
		return EquityGrantRecord{}, err
	}
	if req.Grant.Archived {
		return EquityGrantRecord{}, contractjson.At("grant", contractjson.At("archived", errors.New("archived is read-only on save; use archive-equity-grant")))
	}
	grant, err := normalizeAndValidateEquityGrant(req.Grant)
	if err != nil {
		return EquityGrantRecord{}, contractjson.At("grant", err)
	}
	raw, err := json.Marshal(grant)
	if err != nil {
		return EquityGrantRecord{}, err
	}
	return transaction(ctx, h.db.Update, func(tx household.Writer) (EquityGrantRecord, error) {
		key := storage.K(equityGrantCollection, grant.ID)
		old, err := storage.Get[equityGrantStoredRecord](tx, key)
		if err != nil && !errors.Is(err, household.ErrNotFound) {
			return EquityGrantRecord{}, err
		}
		nextRev, err := checkCreateOrEditCounterRevision("revision", req.Revision, old.Revision)
		if err != nil {
			if errors.Is(err, ErrRevisionConflict) {
				if old.Revision == 0 {
					return EquityGrantRecord{}, fmt.Errorf("%w: equity grant %q does not exist", ErrRevisionConflict, grant.ID)
				}
				return EquityGrantRecord{}, fmt.Errorf("%w: equity grant %q is at revision %s", ErrRevisionConflict, grant.ID, RevisionFromInt64(old.Revision))
			}
			return EquityGrantRecord{}, err
		}
		if old.Revision > 0 {
			prior, err := old.decode(grant.ID)
			if err != nil {
				return EquityGrantRecord{}, err
			}
			if prior.Grant.Archived {
				return EquityGrantRecord{}, contractjson.At("grant", contractjson.At("id", fmt.Errorf("cannot edit archived equity grant %q", grant.ID)))
			}
		}
		stored := equityGrantStoredRecord{Revision: nextRev, Document: string(raw)}
		currentBytes, err := json.Marshal(stored)
		if err != nil {
			return EquityGrantRecord{}, err
		}
		now := time.Now().UTC()
		effectiveAt := grant.GrantDate
		var seedPrior func(tx household.Writer) error
		if old.Revision > 0 {
			effectiveAt = now.Format("2006-01-02")
			prevRev, prevDoc := old.Revision, old.Document
			seedPrior = func(tx household.Writer) error {
				return storage.SeedPriorDocument(tx, "equitygrant_rev", grant.ID, prevRev, prevDoc, "grantDate")
			}
		}
		if err := storage.WriteDual(tx, storage.DualWriteRequest{
			CurrentCollection:  equityGrantCurrentCollection,
			RevisionCollection: equityGrantRevisionCollection,
			EntityParts:        []string{grant.ID},
			CurrentValue:       currentBytes,
			SchemaVersion:      1,
			Revision:           nextRev,
			EffectiveAt:        effectiveAt,
			RecordedAt:         now,
			Payload:            raw,
			SeedPrior:          seedPrior,
		}); err != nil {
			return EquityGrantRecord{}, err
		}
		return EquityGrantRecord{Grant: grant, Revision: RevisionFromInt64(nextRev)}, nil
	})
}

// GetEquityGrant reads one saved equity grant by ID, including archived grants.
func (h *Household) GetEquityGrant(ctx context.Context, id string) (EquityGrantRecord, error) {
	if !equitySlugRe.MatchString(id) {
		return EquityGrantRecord{}, contractjson.At("id", errors.New("id must match ^[a-z0-9][a-z0-9._-]{0,63}$"))
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) (EquityGrantRecord, error) {
		return readEquityGrant(tx, id)
	})
}

// ListEquityGrants lists saved equity grants sorted by ascending grant ID.
// Archived grants are hidden unless IncludeArchived is true.
func (h *Household) ListEquityGrants(ctx context.Context, filter EquityGrantFilter) ([]EquityGrantRecord, error) {
	if filter.Kind != "" && !validEquityGrantKind(filter.Kind) {
		return nil, contractjson.At("kind", errors.New("kind filter must be rsu, iso, or espp"))
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) ([]EquityGrantRecord, error) {
		rows, err := storage.Scan(tx, equityGrantCollection)
		if err != nil {
			return nil, err
		}
		out := []EquityGrantRecord{}
		for _, row := range rows {
			var stored equityGrantStoredRecord
			if err := json.Unmarshal(row.Value, &stored); err != nil {
				return nil, err
			}
			rec, err := stored.decode(row.Parts[0])
			if err != nil {
				return nil, err
			}
			if filter.matches(rec.Grant) {
				out = append(out, rec)
			}
		}
		slices.SortFunc(out, func(a, b EquityGrantRecord) int {
			return strings.Compare(a.Grant.ID, b.Grant.ID)
		})
		return out, nil
	})
}

// ArchiveEquityGrant marks an active equity grant archived at its observed revision.
func (h *Household) ArchiveEquityGrant(ctx context.Context, id string, revision Revision) (EquityGrantRecord, error) {
	if !equitySlugRe.MatchString(id) {
		return EquityGrantRecord{}, contractjson.At("id", errors.New("id must match ^[a-z0-9][a-z0-9._-]{0,63}$"))
	}
	if err := validateRequiredCounterRevision("revision", revision); err != nil {
		return EquityGrantRecord{}, err
	}
	return transaction(ctx, h.db.Update, func(tx household.Writer) (EquityGrantRecord, error) {
		key := storage.K(equityGrantCollection, id)
		old, err := storage.Get[equityGrantStoredRecord](tx, key)
		if err != nil {
			if errors.Is(err, household.ErrNotFound) {
				return EquityGrantRecord{}, fmt.Errorf("equity grant %q: %w", id, household.ErrNotFound)
			}
			return EquityGrantRecord{}, err
		}
		nextRev, err := checkRequiredCounterRevision("revision", revision, old.Revision)
		if err != nil {
			if errors.Is(err, ErrRevisionConflict) {
				return EquityGrantRecord{}, fmt.Errorf("%w: equity grant %q is at revision %s", ErrRevisionConflict, id, RevisionFromInt64(old.Revision))
			}
			return EquityGrantRecord{}, err
		}
		prior, err := old.decode(id)
		if err != nil {
			return EquityGrantRecord{}, err
		}
		if prior.Grant.Archived {
			return EquityGrantRecord{}, contractjson.At("id", fmt.Errorf("equity grant %q is already archived", id))
		}
		prior.Grant.Archived = true
		raw, err := json.Marshal(prior.Grant)
		if err != nil {
			return EquityGrantRecord{}, err
		}
		stored := equityGrantStoredRecord{Revision: nextRev, Document: string(raw)}
		currentBytes, err := json.Marshal(stored)
		if err != nil {
			return EquityGrantRecord{}, err
		}
		now := time.Now().UTC()
		prevRev, prevDoc := old.Revision, old.Document
		if err := storage.WriteDual(tx, storage.DualWriteRequest{
			CurrentCollection:  equityGrantCurrentCollection,
			RevisionCollection: equityGrantRevisionCollection,
			EntityParts:        []string{id},
			CurrentValue:       currentBytes,
			SchemaVersion:      1,
			Revision:           nextRev,
			EffectiveAt:        now.Format("2006-01-02"),
			RecordedAt:         now,
			Payload:            raw,
			SeedPrior: func(tx household.Writer) error {
				return storage.SeedPriorDocument(tx, "equitygrant_rev", id, prevRev, prevDoc, "grantDate")
			},
		}); err != nil {
			return EquityGrantRecord{}, err
		}
		return EquityGrantRecord{Grant: prior.Grant, Revision: RevisionFromInt64(nextRev)}, nil
	})
}
