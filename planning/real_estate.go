package planning

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/budget"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

const (
	realEstateCollection         = "realestate"
	realEstateCurrentCollection  = "v1/realestate"
	realEstateRevisionCollection = "v1/realestate_rev"
)

// RealEstateProperty records a saved household primary residence, residential
// rental, or converted residence property with optional LenderLoan linkage.
type RealEstateProperty struct {
	ID                        string `json:"id"`
	Name                      string `json:"name"`
	Kind                      string `json:"kind"`
	Owner                     string `json:"owner"`
	PurchaseDate              string `json:"purchaseDate"`
	PurchasePrice             USD    `json:"purchasePrice"`
	ClosingCosts              USD    `json:"closingCosts,omitempty"`
	LandValue                 USD    `json:"landValue,omitempty"`
	CapitalImprovements       USD    `json:"capitalImprovements,omitempty"`
	CostBasisAdjustmentUSD    *USD   `json:"costBasisAdjustmentUsd,omitempty"`
	InServiceDate             string `json:"inServiceDate,omitempty"`
	PrimaryResidenceStartDate string `json:"primaryResidenceStartDate,omitempty"`
	PrimaryResidenceEndDate   string `json:"primaryResidenceEndDate,omitempty"`
	LenderLoanID              string `json:"lenderLoanId,omitempty"`
	Archived                  bool   `json:"archived,omitempty"`
}

func (p *RealEstateProperty) UnmarshalJSON(raw []byte) error {
	type wire RealEstateProperty
	return contractjson.Object(raw, (*wire)(p))
}

// SaveRealEstatePropertyRequest creates or updates a real estate property with
// optimistic revision locking. An empty revision creates a new property at
// revision "1"; a non-empty revision must match the stored revision.
type SaveRealEstatePropertyRequest struct {
	Property RealEstateProperty `json:"property"`
	Revision Revision           `json:"revision,omitempty"`
}

func (q *SaveRealEstatePropertyRequest) UnmarshalJSON(raw []byte) error {
	type wire SaveRealEstatePropertyRequest
	return contractjson.Object(raw, (*wire)(q))
}

// RealEstatePropertyRecord pairs a stored real estate property with its monotonic revision.
type RealEstatePropertyRecord struct {
	Property RealEstateProperty `json:"property"`
	Revision Revision           `json:"revision"`
}

func (r *RealEstatePropertyRecord) UnmarshalJSON(raw []byte) error {
	type wire RealEstatePropertyRecord
	return contractjson.Object(raw, (*wire)(r))
}

// RealEstatePropertyFilter filters saved real estate properties returned by ListRealEstateProperties.
type RealEstatePropertyFilter struct {
	Owner           string `json:"owner,omitempty"`
	Kind            string `json:"kind,omitempty"`
	IncludeArchived bool   `json:"includeArchived,omitempty"`
}

func (f *RealEstatePropertyFilter) UnmarshalJSON(raw []byte) error {
	type wire RealEstatePropertyFilter
	return contractjson.Object(raw, (*wire)(f))
}

type realEstateStoredRecord struct {
	Revision int64  `json:"revision"`
	Document string `json:"property_json"`
}

func validRealEstateKind(kind string) bool {
	switch kind {
	case "primary_residence", "rental", "converted_residence":
		return true
	default:
		return false
	}
}

func normalizeAndValidateRealEstateProperty(p RealEstateProperty) (RealEstateProperty, error) {
	if !equitySlugRe.MatchString(p.ID) {
		return RealEstateProperty{}, contractjson.At("id", errors.New("id must match ^[a-z0-9][a-z0-9._-]{0,63}$"))
	}
	name, err := normalizeEquityText(p.Name, true, 120)
	if err != nil {
		return RealEstateProperty{}, contractjson.At("name", err)
	}
	if !validRealEstateKind(p.Kind) {
		return RealEstateProperty{}, contractjson.At("kind", errors.New("kind must be primary_residence, rental, or converted_residence"))
	}
	owner, err := normalizeEquityText(p.Owner, true, 120)
	if err != nil {
		return RealEstateProperty{}, contractjson.At("owner", err)
	}
	if _, err := parseStrictISODate(p.PurchaseDate); err != nil {
		return RealEstateProperty{}, contractjson.At("purchaseDate", err)
	}
	if p.PurchasePrice.Cents() <= 0 {
		return RealEstateProperty{}, contractjson.At("purchasePrice", errors.New("purchasePrice must be greater than zero"))
	}
	if p.ClosingCosts.Cents() < 0 {
		return RealEstateProperty{}, contractjson.At("closingCosts", errors.New("closingCosts must be nonnegative"))
	}
	if p.LandValue.Cents() < 0 {
		return RealEstateProperty{}, contractjson.At("landValue", errors.New("landValue must be nonnegative"))
	}
	if p.CapitalImprovements.Cents() < 0 {
		return RealEstateProperty{}, contractjson.At("capitalImprovements", errors.New("capitalImprovements must be nonnegative"))
	}
	purchaseAndClosing, err := checkedAdd64(p.PurchasePrice.Cents(), p.ClosingCosts.Cents())
	if err != nil {
		return RealEstateProperty{}, contractjson.At("closingCosts", errors.New("purchasePrice plus closingCosts overflows signed 64-bit cents"))
	}
	baseBasis, err := checkedAdd64(purchaseAndClosing, p.CapitalImprovements.Cents())
	if err != nil {
		return RealEstateProperty{}, contractjson.At("capitalImprovements", errors.New("total property basis overflows signed 64-bit cents"))
	}
	var costBasisAdj *USD
	if p.CostBasisAdjustmentUSD != nil {
		adjustedBasis, err := checkedAdd64(baseBasis, p.CostBasisAdjustmentUSD.Cents())
		if err != nil {
			return RealEstateProperty{}, contractjson.At("costBasisAdjustmentUsd", errors.New("total property basis with costBasisAdjustmentUsd overflows signed 64-bit cents"))
		}
		if adjustedBasis < 0 {
			return RealEstateProperty{}, contractjson.At("costBasisAdjustmentUsd", errors.New("total property basis after costBasisAdjustmentUsd must be nonnegative"))
		}
		adj := *p.CostBasisAdjustmentUSD
		costBasisAdj = &adj
	}

	switch p.Kind {
	case "primary_residence":
		if p.InServiceDate != "" {
			return RealEstateProperty{}, contractjson.At("inServiceDate", errors.New("inServiceDate is only allowed for rental or converted_residence properties"))
		}
		if err := validatePrimaryResidenceDates(p.PurchaseDate, p.PrimaryResidenceStartDate, p.PrimaryResidenceEndDate); err != nil {
			return RealEstateProperty{}, err
		}
	case "rental":
		if p.LandValue.Cents() >= p.PurchasePrice.Cents() {
			return RealEstateProperty{}, contractjson.At("landValue", errors.New("landValue must be less than purchasePrice for rental properties"))
		}
		if err := validateInServiceDate(p.PurchaseDate, p.InServiceDate); err != nil {
			return RealEstateProperty{}, err
		}
		if p.PrimaryResidenceStartDate != "" {
			return RealEstateProperty{}, contractjson.At("primaryResidenceStartDate", errors.New("primaryResidenceStartDate is only allowed for primary_residence or converted_residence properties"))
		}
		if p.PrimaryResidenceEndDate != "" {
			return RealEstateProperty{}, contractjson.At("primaryResidenceEndDate", errors.New("primaryResidenceEndDate is only allowed for primary_residence or converted_residence properties"))
		}
	case "converted_residence":
		if p.LandValue.Cents() >= p.PurchasePrice.Cents() {
			return RealEstateProperty{}, contractjson.At("landValue", errors.New("landValue must be less than purchasePrice for converted_residence properties"))
		}
		if err := validateInServiceDate(p.PurchaseDate, p.InServiceDate); err != nil {
			return RealEstateProperty{}, err
		}
		if err := validatePrimaryResidenceDates(p.PurchaseDate, p.PrimaryResidenceStartDate, p.PrimaryResidenceEndDate); err != nil {
			return RealEstateProperty{}, err
		}
	}

	if p.LenderLoanID != "" && !budget.ValidEnvelopeID(p.LenderLoanID) {
		return RealEstateProperty{}, contractjson.At("lenderLoanId", errors.New("lenderLoanId must match ^[a-z0-9][a-z0-9-]{0,63}$"))
	}

	return RealEstateProperty{
		ID:                        p.ID,
		Name:                      name,
		Kind:                      p.Kind,
		Owner:                     owner,
		PurchaseDate:              p.PurchaseDate,
		PurchasePrice:             p.PurchasePrice,
		ClosingCosts:              p.ClosingCosts,
		LandValue:                 p.LandValue,
		CapitalImprovements:       p.CapitalImprovements,
		CostBasisAdjustmentUSD:    costBasisAdj,
		InServiceDate:             p.InServiceDate,
		PrimaryResidenceStartDate: p.PrimaryResidenceStartDate,
		PrimaryResidenceEndDate:   p.PrimaryResidenceEndDate,
		LenderLoanID:              p.LenderLoanID,
		Archived:                  p.Archived,
	}, nil
}

func validateInServiceDate(purchaseDate, inServiceDate string) error {
	if inServiceDate == "" {
		return contractjson.At("inServiceDate", errors.New("inServiceDate is required for rental and converted_residence properties"))
	}
	if _, err := parseStrictISODate(inServiceDate); err != nil {
		return contractjson.At("inServiceDate", err)
	}
	if inServiceDate < purchaseDate {
		return contractjson.At("inServiceDate", errors.New("inServiceDate cannot precede purchaseDate"))
	}
	return nil
}

func validatePrimaryResidenceDates(purchaseDate, startDate, endDate string) error {
	if startDate == "" {
		return contractjson.At("primaryResidenceStartDate", errors.New("primaryResidenceStartDate is required for primary_residence and converted_residence properties"))
	}
	if _, err := parseStrictISODate(startDate); err != nil {
		return contractjson.At("primaryResidenceStartDate", err)
	}
	if startDate < purchaseDate {
		return contractjson.At("primaryResidenceStartDate", errors.New("primaryResidenceStartDate cannot precede purchaseDate"))
	}
	if endDate == "" {
		return contractjson.At("primaryResidenceEndDate", errors.New("primaryResidenceEndDate is required for primary_residence and converted_residence properties"))
	}
	if _, err := parseStrictISODate(endDate); err != nil {
		return contractjson.At("primaryResidenceEndDate", err)
	}
	if endDate < startDate {
		return contractjson.At("primaryResidenceEndDate", errors.New("primaryResidenceEndDate cannot precede primaryResidenceStartDate"))
	}
	return nil
}

func (r realEstateStoredRecord) decode(id string) (RealEstatePropertyRecord, error) {
	if r.Revision <= 0 {
		return RealEstatePropertyRecord{}, errors.New("invalid stored real estate property revision")
	}
	var prop RealEstateProperty
	if err := json.Unmarshal([]byte(r.Document), &prop); err != nil {
		return RealEstatePropertyRecord{}, err
	}
	if prop.ID != id {
		return RealEstatePropertyRecord{}, errors.New("invalid stored real estate property identity")
	}
	normalized, err := normalizeAndValidateRealEstateProperty(prop)
	if err != nil {
		return RealEstatePropertyRecord{}, err
	}
	return RealEstatePropertyRecord{Property: normalized, Revision: RevisionFromInt64(r.Revision)}, nil
}

func readRealEstateProperty(tx household.Reader, id string) (RealEstatePropertyRecord, error) {
	rec, err := storage.Get[realEstateStoredRecord](tx, storage.K(realEstateCollection, id))
	if err != nil {
		if errors.Is(err, household.ErrNotFound) {
			return RealEstatePropertyRecord{}, fmt.Errorf("real estate property %q: %w", id, household.ErrNotFound)
		}
		return RealEstatePropertyRecord{}, err
	}
	return rec.decode(id)
}

func (f RealEstatePropertyFilter) matches(p RealEstateProperty) bool {
	if p.Archived && !f.IncludeArchived {
		return false
	}
	if f.Owner != "" && !strings.EqualFold(p.Owner, f.Owner) {
		return false
	}
	if f.Kind != "" && p.Kind != f.Kind {
		return false
	}
	return true
}

// SaveRealEstateProperty creates or updates a household real estate property using
// optimistic revision locking. When property.LenderLoanID is set, the referenced
// LenderLoan is validated inside the same write transaction and must exist and be active.
// Archived properties cannot be edited via SaveRealEstateProperty.
func (h *Household) SaveRealEstateProperty(ctx context.Context, req SaveRealEstatePropertyRequest) (RealEstatePropertyRecord, error) {
	if err := validateCreateOrEditCounterRevision("revision", req.Revision); err != nil {
		return RealEstatePropertyRecord{}, err
	}
	if req.Property.Archived {
		return RealEstatePropertyRecord{}, contractjson.At("property", contractjson.At("archived", errors.New("archived is read-only on save; use archive-real-estate-property")))
	}
	prop, err := normalizeAndValidateRealEstateProperty(req.Property)
	if err != nil {
		return RealEstatePropertyRecord{}, contractjson.At("property", err)
	}
	raw, err := json.Marshal(prop)
	if err != nil {
		return RealEstatePropertyRecord{}, err
	}
	return transaction(ctx, h.db.Update, func(tx household.Writer) (RealEstatePropertyRecord, error) {
		key := storage.K(realEstateCollection, prop.ID)
		old, err := storage.Get[realEstateStoredRecord](tx, key)
		if err != nil && !errors.Is(err, household.ErrNotFound) {
			return RealEstatePropertyRecord{}, err
		}
		nextRev, err := checkCreateOrEditCounterRevision("revision", req.Revision, old.Revision)
		if err != nil {
			if errors.Is(err, ErrRevisionConflict) {
				if old.Revision == 0 {
					return RealEstatePropertyRecord{}, fmt.Errorf("%w: real estate property %q does not exist", ErrRevisionConflict, prop.ID)
				}
				return RealEstatePropertyRecord{}, fmt.Errorf("%w: real estate property %q is at revision %s", ErrRevisionConflict, prop.ID, RevisionFromInt64(old.Revision))
			}
			return RealEstatePropertyRecord{}, err
		}
		if old.Revision > 0 {
			prior, err := old.decode(prop.ID)
			if err != nil {
				return RealEstatePropertyRecord{}, err
			}
			if prior.Property.Archived {
				return RealEstatePropertyRecord{}, contractjson.At("property", contractjson.At("id", fmt.Errorf("cannot edit archived real estate property %q", prop.ID)))
			}
		}
		if prop.LenderLoanID != "" {
			plan, err := budget.Records(ctx, tx)
			if err != nil {
				return RealEstatePropertyRecord{}, err
			}
			loan, err := findLenderLoan(plan, prop.LenderLoanID)
			if err != nil {
				return RealEstatePropertyRecord{}, err
			}
			if loan.Archived {
				return RealEstatePropertyRecord{}, contractjson.At("property", contractjson.At("lenderLoanId", fmt.Errorf("lender loan %q is archived and cannot be linked", loan.ID)))
			}
			if loan.PropertyID != "" && loan.PropertyID != prop.ID {
				return RealEstatePropertyRecord{}, contractjson.At("property", contractjson.At("lenderLoanId", fmt.Errorf("lender loan %q is already linked to property %q", loan.ID, loan.PropertyID)))
			}
		}
		stored := realEstateStoredRecord{Revision: nextRev, Document: string(raw)}
		currentBytes, err := json.Marshal(stored)
		if err != nil {
			return RealEstatePropertyRecord{}, err
		}
		now := time.Now().UTC()
		effectiveAt := prop.PurchaseDate
		var seedPrior func(tx household.Writer) error
		if old.Revision > 0 {
			effectiveAt = now.Format("2006-01-02")
			prevRev, prevDoc := old.Revision, old.Document
			seedPrior = func(tx household.Writer) error {
				return storage.SeedPriorDocument(tx, "realestate_rev", prop.ID, prevRev, prevDoc, "purchaseDate")
			}
		}
		if err := storage.WriteDual(tx, storage.DualWriteRequest{
			CurrentCollection:  realEstateCurrentCollection,
			RevisionCollection: realEstateRevisionCollection,
			EntityParts:        []string{prop.ID},
			CurrentValue:       currentBytes,
			SchemaVersion:      1,
			Revision:           nextRev,
			EffectiveAt:        effectiveAt,
			RecordedAt:         now,
			Payload:            raw,
			SeedPrior:          seedPrior,
		}); err != nil {
			return RealEstatePropertyRecord{}, err
		}
		return RealEstatePropertyRecord{Property: prop, Revision: RevisionFromInt64(nextRev)}, nil
	})
}

// GetRealEstateProperty reads one saved real estate property by ID, including archived properties.
func (h *Household) GetRealEstateProperty(ctx context.Context, id string) (RealEstatePropertyRecord, error) {
	if !equitySlugRe.MatchString(id) {
		return RealEstatePropertyRecord{}, contractjson.At("id", errors.New("id must match ^[a-z0-9][a-z0-9._-]{0,63}$"))
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) (RealEstatePropertyRecord, error) {
		return readRealEstateProperty(tx, id)
	})
}

// ListRealEstateProperties lists saved real estate properties sorted by ascending property ID.
// Archived properties are hidden unless IncludeArchived is true.
func (h *Household) ListRealEstateProperties(ctx context.Context, filter RealEstatePropertyFilter) ([]RealEstatePropertyRecord, error) {
	if filter.Kind != "" && !validRealEstateKind(filter.Kind) {
		return nil, contractjson.At("kind", errors.New("kind filter must be primary_residence, rental, or converted_residence"))
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) ([]RealEstatePropertyRecord, error) {
		rows, err := storage.Scan(tx, realEstateCollection)
		if err != nil {
			return nil, err
		}
		out := []RealEstatePropertyRecord{}
		for _, row := range rows {
			var stored realEstateStoredRecord
			if err := json.Unmarshal(row.Value, &stored); err != nil {
				return nil, err
			}
			rec, err := stored.decode(row.Parts[0])
			if err != nil {
				return nil, err
			}
			if filter.matches(rec.Property) {
				out = append(out, rec)
			}
		}
		slices.SortFunc(out, func(a, b RealEstatePropertyRecord) int {
			return strings.Compare(a.Property.ID, b.Property.ID)
		})
		return out, nil
	})
}

// ArchiveRealEstateProperty marks an active real estate property archived at its observed revision.
func (h *Household) ArchiveRealEstateProperty(ctx context.Context, id string, revision Revision) (RealEstatePropertyRecord, error) {
	if !equitySlugRe.MatchString(id) {
		return RealEstatePropertyRecord{}, contractjson.At("id", errors.New("id must match ^[a-z0-9][a-z0-9._-]{0,63}$"))
	}
	if err := validateRequiredCounterRevision("revision", revision); err != nil {
		return RealEstatePropertyRecord{}, err
	}
	return transaction(ctx, h.db.Update, func(tx household.Writer) (RealEstatePropertyRecord, error) {
		key := storage.K(realEstateCollection, id)
		old, err := storage.Get[realEstateStoredRecord](tx, key)
		if err != nil {
			if errors.Is(err, household.ErrNotFound) {
				return RealEstatePropertyRecord{}, fmt.Errorf("real estate property %q: %w", id, household.ErrNotFound)
			}
			return RealEstatePropertyRecord{}, err
		}
		nextRev, err := checkRequiredCounterRevision("revision", revision, old.Revision)
		if err != nil {
			if errors.Is(err, ErrRevisionConflict) {
				return RealEstatePropertyRecord{}, fmt.Errorf("%w: real estate property %q is at revision %s", ErrRevisionConflict, id, RevisionFromInt64(old.Revision))
			}
			return RealEstatePropertyRecord{}, err
		}
		prior, err := old.decode(id)
		if err != nil {
			return RealEstatePropertyRecord{}, err
		}
		if prior.Property.Archived {
			return RealEstatePropertyRecord{}, contractjson.At("id", fmt.Errorf("real estate property %q is already archived", id))
		}
		prior.Property.Archived = true
		raw, err := json.Marshal(prior.Property)
		if err != nil {
			return RealEstatePropertyRecord{}, err
		}
		stored := realEstateStoredRecord{Revision: nextRev, Document: string(raw)}
		currentBytes, err := json.Marshal(stored)
		if err != nil {
			return RealEstatePropertyRecord{}, err
		}
		now := time.Now().UTC()
		prevRev, prevDoc := old.Revision, old.Document
		if err := storage.WriteDual(tx, storage.DualWriteRequest{
			CurrentCollection:  realEstateCurrentCollection,
			RevisionCollection: realEstateRevisionCollection,
			EntityParts:        []string{id},
			CurrentValue:       currentBytes,
			SchemaVersion:      1,
			Revision:           nextRev,
			EffectiveAt:        now.Format("2006-01-02"),
			RecordedAt:         now,
			Payload:            raw,
			SeedPrior: func(tx household.Writer) error {
				return storage.SeedPriorDocument(tx, "realestate_rev", id, prevRev, prevDoc, "purchaseDate")
			},
		}); err != nil {
			return RealEstatePropertyRecord{}, err
		}
		return RealEstatePropertyRecord{Property: prior.Property, Revision: RevisionFromInt64(nextRev)}, nil
	})
}
