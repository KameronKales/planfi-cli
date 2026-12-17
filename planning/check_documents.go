package planning

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
)

type evaluatedCheckDocument struct {
	doc      DocumentRef
	expired  bool
	verified bool
}

// CheckDocuments deterministically evaluates a household's dated core-document
// checklist inside a single read-only snapshot transaction using C0
// effective-date selection as of req.AsOf (with history known at query time;
// tombstoned winners absent).
//
// Each requirement is evaluated in input order:
//   - Unresolved or archived native/registry targets yield unknown_target with
//     documentIds: [], while declared policy: and other: refs are accepted.
//   - Eligible active documents must match exact kind, canonical linkedRef
//     (household-wide empty linkedRefs cannot satisfy a scoped requirement),
//     exact poaType/taxYear, and payload effectiveDate <= req.AsOf.
//   - Status precedence is current (unexpired and verifiedAt <= end of req.AsOf
//     UTC day) > unverified (unexpired without such attestation) > expired
//     (expiresOn < req.AsOf; expiresOn is inclusive and omitted expiresOn means
//     no recorded expiry) > missing.
//   - Matching documentIds for the winning status are returned in sorted
//     ascending order ([] for missing and unknown_target), and complete is true
//     iff every check row is current.
//
// CheckDocuments performs zero filesystem or network I/O and omits all local
// URIs and advisor contact details from results and diagnostics.
func (h *Household) CheckDocuments(ctx context.Context, req CheckDocumentsRequest) (CheckDocumentsResult, error) {
	if err := req.Validate(); err != nil {
		return CheckDocumentsResult{}, err
	}
	endOfAsOfDay, err := endOfCivilUTCDay(req.AsOf)
	if err != nil {
		return CheckDocumentsResult{}, contractjson.At("asOf", err)
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) (CheckDocumentsResult, error) {
		return checkDocumentsTx(ctx, tx, req, endOfAsOfDay)
	})
}

func endOfCivilUTCDay(civilDate string) (time.Time, error) {
	day, err := time.Parse("2006-01-02", civilDate)
	if err != nil {
		return time.Time{}, err
	}
	return time.Date(day.Year(), day.Month(), day.Day(), 23, 59, 59, 999_999_999, time.UTC), nil
}

// wrapCheckDocumentsStorageError converts stored-record decode or integrity
// failures into non-invalid_input storage errors without leaking local URIs or
// contact details, while preserving ErrUnsupportedSchemaVersion and context
// cancellation errors for errors.Is checks.
func wrapCheckDocumentsStorageError(scope string, err error) error {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	if errors.Is(err, ErrUnsupportedSchemaVersion) {
		return fmt.Errorf("%s: %w", scope, err)
	}
	if ptr, ok := contractjson.Pointer(err); ok {
		return fmt.Errorf("%s: corrupt stored metadata (%s)", scope, ptr)
	}
	if errors.Is(err, contractjson.ErrInvalidInput) {
		return fmt.Errorf("%s: corrupt stored metadata", scope)
	}
	return fmt.Errorf("%s: %s", scope, err.Error())
}

func loadEligibleCheckDocuments(
	ctx context.Context,
	tx household.Reader,
	asOf string,
	endOfAsOfDay time.Time,
) ([]evaluatedCheckDocument, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	records, err := ScanAsOf[DocumentRef](
		tx,
		documentRefRevisionCollection,
		nil,
		AsOfQuery{
			EffectiveDate:     asOf,
			RecordedCutoff:    nil,
			IncludeTombstoned: false,
		},
		documentSchemaVersion,
		nil,
	)
	if err != nil {
		return nil, wrapCheckDocumentsStorageError("check documents scan", err)
	}

	eligible := make([]evaluatedCheckDocument, 0, len(records))
	for _, rec := range records {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if len(rec.EntityParts) != 1 || rec.EntityParts[0] == "" {
			return nil, fmt.Errorf("check documents: corrupt document key %v", rec.EntityParts)
		}
		if rec.Envelope.Status != EnvelopeStatusActive {
			continue
		}
		id := rec.EntityParts[0]
		if rec.Envelope.Payload.ID != id {
			return nil, fmt.Errorf("check documents %q: payload id %q does not match key", id, rec.Envelope.Payload.ID)
		}
		doc, err := rec.Envelope.Payload.Canonical()
		if err != nil {
			return nil, wrapCheckDocumentsStorageError(fmt.Sprintf("check documents %q", id), err)
		}
		// Future payload effectiveDate cannot satisfy an earlier review date.
		if doc.EffectiveDate > asOf {
			continue
		}

		expired := doc.ExpiresOn != "" && doc.ExpiresOn < asOf
		verified := false
		if doc.VerifiedAt != "" {
			verifiedTime, err := ValidateDocumentUTCInstant(doc.VerifiedAt)
			if err != nil {
				return nil, wrapCheckDocumentsStorageError(fmt.Sprintf("check documents %q", id), err)
			}
			verified = !verifiedTime.After(endOfAsOfDay)
		}

		eligible = append(eligible, evaluatedCheckDocument{
			doc:      doc,
			expired:  expired,
			verified: verified,
		})
	}
	return eligible, nil
}

func matchesCheckDocumentRequirement(doc DocumentRef, req CheckDocumentRequirement) bool {
	if doc.Kind != req.Kind {
		return false
	}
	if doc.POAType != req.POAType || doc.TaxYear != req.TaxYear {
		return false
	}
	if len(doc.LinkedRefs) == 0 {
		return false
	}
	return slices.Contains(doc.LinkedRefs, req.LinkedRef)
}

func evaluateCheckDocumentRequirement(
	req CheckDocumentRequirement,
	eligible []evaluatedCheckDocument,
) CheckDocumentRow {
	var (
		currentIDs    []string
		unverifiedIDs []string
		expiredIDs    []string
	)
	for _, entry := range eligible {
		if !matchesCheckDocumentRequirement(entry.doc, req) {
			continue
		}
		switch {
		case entry.expired:
			expiredIDs = append(expiredIDs, entry.doc.ID)
		case entry.verified:
			currentIDs = append(currentIDs, entry.doc.ID)
		default:
			unverifiedIDs = append(unverifiedIDs, entry.doc.ID)
		}
	}

	switch {
	case len(currentIDs) > 0:
		slices.Sort(currentIDs)
		return CheckDocumentRow{
			Requirement: req,
			Status:      CheckDocumentStatusCurrent,
			DocumentIDs: currentIDs,
		}
	case len(unverifiedIDs) > 0:
		slices.Sort(unverifiedIDs)
		return CheckDocumentRow{
			Requirement: req,
			Status:      CheckDocumentStatusUnverified,
			DocumentIDs: unverifiedIDs,
		}
	case len(expiredIDs) > 0:
		slices.Sort(expiredIDs)
		return CheckDocumentRow{
			Requirement: req,
			Status:      CheckDocumentStatusExpired,
			DocumentIDs: expiredIDs,
		}
	default:
		return CheckDocumentRow{
			Requirement: req,
			Status:      CheckDocumentStatusMissing,
			DocumentIDs: []string{},
		}
	}
}

func checkDocumentsTx(
	ctx context.Context,
	tx household.Reader,
	req CheckDocumentsRequest,
	endOfAsOfDay time.Time,
) (CheckDocumentsResult, error) {
	eligible, err := loadEligibleCheckDocuments(ctx, tx, req.AsOf, endOfAsOfDay)
	if err != nil {
		return CheckDocumentsResult{}, err
	}

	resolvedTargets := make(map[AssetRef]bool, len(req.Requirements))
	checks := make([]CheckDocumentRow, 0, len(req.Requirements))
	complete := true

	for _, reqItem := range req.Requirements {
		if err := ctx.Err(); err != nil {
			return CheckDocumentsResult{}, err
		}

		resolved, cached := resolvedTargets[reqItem.LinkedRef]
		if !cached {
			resolved, _, err = resolveActiveAssetRefTarget(tx, reqItem.LinkedRef)
			if err != nil {
				return CheckDocumentsResult{}, wrapCheckDocumentsStorageError(
					fmt.Sprintf("check documents target %q", reqItem.LinkedRef),
					err,
				)
			}
			resolvedTargets[reqItem.LinkedRef] = resolved
		}
		if !resolved {
			checks = append(checks, CheckDocumentRow{
				Requirement: reqItem,
				Status:      CheckDocumentStatusUnknownTarget,
				DocumentIDs: []string{},
			})
			complete = false
			continue
		}

		row := evaluateCheckDocumentRequirement(reqItem, eligible)
		if row.Status != CheckDocumentStatusCurrent {
			complete = false
		}
		checks = append(checks, row)
	}

	return CheckDocumentsResult{
		AsOf:     req.AsOf,
		Complete: complete,
		Checks:   checks,
	}, nil
}
