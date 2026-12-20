package planning

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/budget"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

func decodeSyncCoverageStoredEnvelope(rawRow []byte) (int64, VersionedEnvelope[SyncCoverage], error) {
	var zero VersionedEnvelope[SyncCoverage]
	var stored storage.RevisionRecord
	if err := json.Unmarshal(rawRow, &stored); err != nil {
		return 0, zero, fmt.Errorf("decode stored sync coverage: %w", err)
	}
	if stored.Revision <= 0 {
		return 0, zero, errors.New("invalid stored sync coverage revision")
	}
	env, err := DecodeVersioned[SyncCoverage]([]byte(stored.Envelope), SyncCoverageSchemaVersion, nil)
	if err != nil {
		return 0, zero, err
	}
	if env.Revision != RevisionFromInt64(stored.Revision) {
		return 0, zero, fmt.Errorf("stored sync coverage revision %d does not match envelope revision %q", stored.Revision, env.Revision)
	}
	return stored.Revision, env, nil
}

func encodeSyncCoverageCurrentRecord(env VersionedEnvelope[SyncCoverage], rev int64) ([]byte, json.RawMessage, error) {
	payloadRaw, err := json.Marshal(env.Payload)
	if err != nil {
		return nil, nil, err
	}
	envJSON, err := storage.EncodeEnvelope(storage.VersionedEnvelope[json.RawMessage]{
		SchemaVersion: env.SchemaVersion,
		Revision:      env.Revision.String(),
		Status:        storage.EnvelopeStatus(env.Status),
		EffectiveAt:   env.EffectiveAt,
		RecordedAt:    env.RecordedAt,
		ActorEntityID: env.ActorEntityID,
		SourceDocID:   env.SourceDocID,
		ProposalID:    env.ProposalID,
		Payload:       json.RawMessage(payloadRaw),
	})
	if err != nil {
		return nil, nil, err
	}
	currentBytes, err := json.Marshal(storage.RevisionRecord{
		Revision: rev,
		Envelope: string(envJSON),
	})
	if err != nil {
		return nil, nil, err
	}
	return currentBytes, json.RawMessage(payloadRaw), nil
}

// loadSyncCoverageTx reads the current active SyncCoverage envelope for
// canonical composite id "<sourceId>|<domain>|<scope>" from v1/synccoverage.
// Returns (0, zero, false, nil) when absent or tombstoned, and fails closed
// with ErrUnsupportedSchemaVersion when schemaVersion > SyncCoverageSchemaVersion.
func loadSyncCoverageTx(tx household.Reader, id string) (int64, VersionedEnvelope[SyncCoverage], bool, error) {
	var zero VersionedEnvelope[SyncCoverage]
	if tx == nil {
		return 0, zero, false, contractjson.Invalid(errors.New("household reader is required"))
	}
	raw, err := tx.Get(household.Key{Collection: syncCoverageCollection, Parts: []string{id}})
	if err != nil {
		if errors.Is(err, household.ErrNotFound) {
			return 0, zero, false, nil
		}
		return 0, zero, false, err
	}
	rev, env, err := decodeSyncCoverageStoredEnvelope(raw)
	if err != nil {
		return 0, zero, false, err
	}
	if env.Status != EnvelopeStatusActive {
		return 0, zero, false, nil
	}
	if env.Payload.ID != id {
		return 0, zero, false, fmt.Errorf("stored sync coverage payload id %q does not match key %q", env.Payload.ID, id)
	}
	canon, err := env.Payload.Canonical()
	if err != nil {
		return 0, zero, false, fmt.Errorf("invalid stored sync coverage payload: %w", err)
	}
	env.Payload = canon
	return rev, env, true, nil
}

// listActiveSyncCoveragesTx reads all active SyncCoverage envelopes from
// v1/synccoverage sorted ascending by canonical composite ID.
func listActiveSyncCoveragesTx(tx household.Reader) ([]VersionedEnvelope[SyncCoverage], error) {
	if tx == nil {
		return nil, contractjson.Invalid(errors.New("household reader is required"))
	}
	rows, err := tx.Scan(syncCoverageCollection, household.ScanOptions{})
	if err != nil {
		return nil, err
	}
	out := make([]VersionedEnvelope[SyncCoverage], 0, len(rows))
	for _, row := range rows {
		_, env, err := decodeSyncCoverageStoredEnvelope(row.Value)
		if err != nil {
			return nil, err
		}
		if env.Status != EnvelopeStatusActive {
			continue
		}
		if len(row.Parts) != 1 || env.Payload.ID != row.Parts[0] {
			return nil, fmt.Errorf("stored sync coverage payload id %q does not match key %v", env.Payload.ID, row.Parts)
		}
		canon, err := env.Payload.Canonical()
		if err != nil {
			return nil, fmt.Errorf("invalid stored sync coverage payload: %w", err)
		}
		env.Payload = canon
		out = append(out, env)
	}
	slices.SortFunc(out, func(a, b VersionedEnvelope[SyncCoverage]) int {
		return strings.Compare(a.Payload.ID, b.Payload.ID)
	})
	return out, nil
}

// parseSyncCivilDate parses a strict YYYY-MM-DD civil date in UTC.
func parseSyncCivilDate(raw string) (time.Time, error) {
	if len(raw) != 10 {
		return time.Time{}, fmt.Errorf("invalid civil date %q", raw)
	}
	t, err := time.Parse("2006-01-02", raw)
	if err != nil || t.Format("2006-01-02") != raw {
		return time.Time{}, fmt.Errorf("invalid civil date %q", raw)
	}
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC), nil
}

// syncCivilDayNumber computes the exact proleptic Gregorian civil day number
// (days since 1970-01-01) without time.Duration overflow risk across 0001..9999.
func syncCivilDayNumber(t time.Time) int64 {
	y := int64(t.Year())
	m := int64(t.Month())
	d := int64(t.Day())
	if m <= 2 {
		y--
	}
	era := y / 400
	if y < 0 {
		era = (y - 399) / 400
	}
	yoe := y - era*400
	var mAdj int64
	if m > 2 {
		mAdj = m - 3
	} else {
		mAdj = m + 9
	}
	doy := (153*mAdj+2)/5 + d - 1
	doe := yoe*365 + yoe/4 - yoe/100 + doy
	return era*146097 + doe - 719468
}

func syncCalendarDaysBetween(fromDate, toDate string) (int, error) {
	tf, err := parseSyncCivilDate(fromDate)
	if err != nil {
		return 0, err
	}
	tt, err := parseSyncCivilDate(toDate)
	if err != nil {
		return 0, err
	}
	return int(syncCivilDayNumber(tt) - syncCivilDayNumber(tf)), nil
}

func addSyncCivilDays(date string, days int) (string, error) {
	t, err := parseSyncCivilDate(date)
	if err != nil {
		return "", err
	}
	return t.AddDate(0, 0, days).Format("2006-01-02"), nil
}

// coalesceDateRanges sorts and merges overlapping or adjacent civil-date
// ranges where next.From <= prev.Through + 1 calendar day.
func coalesceDateRanges(windows []DateRange) ([]DateRange, error) {
	if len(windows) == 0 {
		return nil, nil
	}
	sorted := slices.Clone(windows)
	slices.SortFunc(sorted, CompareDateRange)
	out := make([]DateRange, 0, len(sorted))
	cur := sorted[0]
	for _, next := range sorted[1:] {
		nextAllowed, err := addSyncCivilDays(cur.Through, 1)
		if err != nil {
			return nil, err
		}
		if next.From <= nextAllowed {
			if next.Through > cur.Through {
				cur.Through = next.Through
			}
			continue
		}
		out = append(out, cur)
		cur = next
	}
	out = append(out, cur)
	return out, nil
}

// subtractDateRanges removes all sorted, disjoint, coalesced covered windows
// from target and returns the remaining uncovered civil-date sub-ranges.
func subtractDateRanges(target DateRange, covered []DateRange) ([]DateRange, error) {
	if target.From > target.Through {
		return nil, nil
	}
	if len(covered) == 0 {
		return []DateRange{target}, nil
	}
	var out []DateRange
	curFrom := target.From
	for _, w := range covered {
		if w.Through < curFrom {
			continue
		}
		if w.From > target.Through {
			break
		}
		if w.From > curFrom {
			gapThrough, err := addSyncCivilDays(w.From, -1)
			if err != nil {
				return nil, err
			}
			if curFrom <= gapThrough {
				out = append(out, DateRange{From: curFrom, Through: gapThrough})
			}
		}
		nextFrom, err := addSyncCivilDays(w.Through, 1)
		if err != nil {
			return nil, err
		}
		curFrom = nextFrom
		if curFrom > target.Through {
			break
		}
	}
	if curFrom <= target.Through {
		out = append(out, DateRange{From: curFrom, Through: target.Through})
	}
	return out, nil
}

func intersectDateRange(a, b DateRange) (DateRange, bool) {
	from := a.From
	if b.From > from {
		from = b.From
	}
	through := a.Through
	if b.Through < through {
		through = b.Through
	}
	if from > through {
		return DateRange{}, false
	}
	return DateRange{From: from, Through: through}, true
}

// computeInternalMissingRanges returns the exact uncovered intervals strictly
// between consecutive coalesced covered windows.
func computeInternalMissingRanges(windows []DateRange) ([]DateRange, error) {
	if len(windows) < 2 {
		return nil, nil
	}
	var out []DateRange
	for i := 1; i < len(windows); i++ {
		gapFrom, err := addSyncCivilDays(windows[i-1].Through, 1)
		if err != nil {
			return nil, err
		}
		gapThrough, err := addSyncCivilDays(windows[i].From, -1)
		if err != nil {
			return nil, err
		}
		if gapFrom <= gapThrough {
			out = append(out, DateRange{From: gapFrom, Through: gapThrough})
		}
	}
	return out, nil
}

// coalesceCoverageGaps merges overlapping or adjacent gaps sharing the same
// Reason and returns them sorted in canonical order.
func coalesceCoverageGaps(gaps []CoverageGap) ([]CoverageGap, error) {
	if len(gaps) == 0 {
		return nil, nil
	}
	sorted := slices.Clone(gaps)
	slices.SortFunc(sorted, CompareCoverageGap)
	out := make([]CoverageGap, 0, len(sorted))
	for _, g := range sorted {
		if len(out) > 0 && out[len(out)-1].Reason == g.Reason {
			nextAllowed, err := addSyncCivilDays(out[len(out)-1].Through, 1)
			if err != nil {
				return nil, err
			}
			if g.From <= nextAllowed {
				if g.Through > out[len(out)-1].Through {
					out[len(out)-1].Through = g.Through
				}
				continue
			}
		}
		out = append(out, g)
	}
	return out, nil
}

func subtractCoveredFromGaps(gaps []CoverageGap, covered []DateRange) ([]CoverageGap, error) {
	if len(gaps) == 0 {
		return nil, nil
	}
	var out []CoverageGap
	for _, g := range gaps {
		rem, err := subtractDateRanges(DateRange{From: g.From, Through: g.Through}, covered)
		if err != nil {
			return nil, err
		}
		for _, r := range rem {
			out = append(out, CoverageGap{From: r.From, Through: r.Through, Reason: g.Reason})
		}
	}
	return coalesceCoverageGaps(out)
}

func isFailureGapReason(reason string) bool {
	return reason == CoverageGapReasonPartialFailure || reason == CoverageGapReasonUnavailable
}

func filterFailureGaps(gaps []CoverageGap) []CoverageGap {
	if len(gaps) == 0 {
		return nil
	}
	var out []CoverageGap
	for _, g := range gaps {
		if isFailureGapReason(g.Reason) {
			out = append(out, g)
		}
	}
	return out
}

// mergeFailureGapIntoGaps subtracts verified covered windows from addedGap,
// strips any overlapping dates from existing gaps so the newest failure reason
// takes precedence on those dates, and returns sorted coalesced gaps.
func mergeFailureGapIntoGaps(existing []CoverageGap, addedGap CoverageGap, covered []DateRange) ([]CoverageGap, error) {
	uncoveredAdded, err := subtractDateRanges(DateRange{From: addedGap.From, Through: addedGap.Through}, covered)
	if err != nil {
		return nil, err
	}
	if len(uncoveredAdded) == 0 {
		return subtractCoveredFromGaps(existing, covered)
	}
	addedRanges, err := coalesceDateRanges(uncoveredAdded)
	if err != nil {
		return nil, err
	}
	remainingExisting, err := subtractCoveredFromGaps(existing, covered)
	if err != nil {
		return nil, err
	}
	var combined []CoverageGap
	for _, g := range remainingExisting {
		rem, err := subtractDateRanges(DateRange{From: g.From, Through: g.Through}, addedRanges)
		if err != nil {
			return nil, err
		}
		for _, r := range rem {
			combined = append(combined, CoverageGap{From: r.From, Through: r.Through, Reason: g.Reason})
		}
	}
	for _, r := range addedRanges {
		combined = append(combined, CoverageGap{From: r.From, Through: r.Through, Reason: addedGap.Reason})
	}
	return coalesceCoverageGaps(combined)
}

// annotateUncoveredWithFailureGaps labels uncovered civil-date ranges with
// matching stored failure gap reasons (partial_failure / unavailable) where
// they overlap and missing_window elsewhere.
func annotateUncoveredWithFailureGaps(uncovered []DateRange, failureGaps []CoverageGap) ([]CoverageGap, error) {
	if len(uncovered) == 0 {
		return nil, nil
	}
	var out []CoverageGap
	for _, u := range uncovered {
		var annotatedRanges []DateRange
		for _, fg := range failureGaps {
			inter, ok := intersectDateRange(u, DateRange{From: fg.From, Through: fg.Through})
			if !ok {
				continue
			}
			out = append(out, CoverageGap{From: inter.From, Through: inter.Through, Reason: fg.Reason})
			annotatedRanges = append(annotatedRanges, inter)
		}
		coalescedAnnotated, err := coalesceDateRanges(annotatedRanges)
		if err != nil {
			return nil, err
		}
		missing, err := subtractDateRanges(u, coalescedAnnotated)
		if err != nil {
			return nil, err
		}
		for _, m := range missing {
			out = append(out, CoverageGap{From: m.From, Through: m.Through, Reason: CoverageGapReasonMissingWindow})
		}
	}
	return coalesceCoverageGaps(out)
}

// recomputeGapsAfterSuccess preserves uncovered portions of earlier failure
// gaps and adds exact missing_window internal gaps strictly between consecutive
// coalesced covered windows.
func recomputeGapsAfterSuccess(windows []DateRange, priorGaps []CoverageGap) (gaps []CoverageGap, unresolvedFailureGaps []CoverageGap, err error) {
	priorFailures := filterFailureGaps(priorGaps)
	unresolvedFailureGaps, err = subtractCoveredFromGaps(priorFailures, windows)
	if err != nil {
		return nil, nil, err
	}
	internalMissing, err := computeInternalMissingRanges(windows)
	if err != nil {
		return nil, nil, err
	}
	var failureRanges []DateRange
	for _, fg := range unresolvedFailureGaps {
		failureRanges = append(failureRanges, DateRange{From: fg.From, Through: fg.Through})
	}
	coalescedFailureRanges, err := coalesceDateRanges(failureRanges)
	if err != nil {
		return nil, nil, err
	}
	combined := make([]CoverageGap, 0, len(unresolvedFailureGaps)+len(internalMissing))
	combined = append(combined, unresolvedFailureGaps...)
	for _, im := range internalMissing {
		rem, subErr := subtractDateRanges(im, coalescedFailureRanges)
		if subErr != nil {
			return nil, nil, subErr
		}
		for _, r := range rem {
			combined = append(combined, CoverageGap{From: r.From, Through: r.Through, Reason: CoverageGapReasonMissingWindow})
		}
	}
	gaps, err = coalesceCoverageGaps(combined)
	if err != nil {
		return nil, nil, err
	}
	return gaps, unresolvedFailureGaps, nil
}

func maxRecordedAtTimestamp(a, b string) (string, error) {
	if a == "" {
		return b, nil
	}
	if b == "" {
		return a, nil
	}
	ta, err := storage.ValidateRecordedAt(a)
	if err != nil {
		return "", err
	}
	tb, err := storage.ValidateRecordedAt(b)
	if err != nil {
		return "", err
	}
	if tb.After(ta) {
		return b, nil
	}
	return a, nil
}

func validateRecordSyncCoverageAllowBackfill(req RecordSyncCoverageRequest) error {
	if req.AllowBackfill && req.Status != SyncCoverageStatusComplete && req.Status != SyncCoverageStatusNoActivity {
		return contractjson.At("allowBackfill", fmt.Errorf("allowBackfill is only permitted for complete or no_activity status, not %s", req.Status))
	}
	return nil
}

type preparedSyncCoverage struct {
	covID        string
	nextRev      int64
	effectiveAt  string
	recordedAt   time.Time
	env          VersionedEnvelope[SyncCoverage]
	currentBytes []byte
	payloadRaw   json.RawMessage
}

// prepareSyncCoverageTx performs all read-only validation, window coalescing,
// gap recomputation, and envelope encoding for a SyncCoverage watermark update
// inside an existing Reader transaction so dryRun evaluation and atomic commit
// share identical logic without writing bytes prematurely.
func prepareSyncCoverageTx(ctx context.Context, tx household.Reader, now time.Time, req RecordSyncCoverageRequest) (preparedSyncCoverage, error) {
	var zero preparedSyncCoverage
	if tx == nil {
		return zero, contractjson.Invalid(errors.New("household reader is required"))
	}
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	if err := req.Validate(); err != nil {
		return zero, err
	}
	if err := validateRecordSyncCoverageAllowBackfill(req); err != nil {
		return zero, err
	}

	var canonTargetRef SourceTargetRef
	if !req.TargetRef.IsEmpty() {
		var err error
		canonTargetRef, err = ParseSourceTargetRef(string(req.TargetRef))
		if err != nil {
			return zero, contractjson.At("targetRef", err)
		}
	}

	_, sourceEnv, err := loadActiveDataSourceTx(tx, req.SourceID)
	if err != nil {
		return zero, err
	}
	if err := validateDataSourceProvenanceRefsTx(tx, req.ActorEntityID, req.SourceDocID); err != nil {
		return zero, err
	}

	ds := sourceEnv.Payload
	if req.Status != SyncCoverageStatusUnsupported {
		if !slices.Contains(ds.SupportedDomains, req.Domain) {
			return zero, contractjson.At("domain", fmt.Errorf("data source %q does not support domain %q", ds.ID, req.Domain))
		}
		if !canonTargetRef.IsEmpty() {
			if _, err := resolveBindingAuthorityFromSource(sourceEnv, req.Domain, canonTargetRef); err != nil {
				return zero, err
			}
		}
	}

	covID, err := FormatSyncCoverageID(req.SourceID, req.Domain, canonTargetRef)
	if err != nil {
		return zero, err
	}

	reqLastSyncedTime, err := storage.ValidateRecordedAt(req.LastSyncedAt)
	if err != nil {
		return zero, contractjson.At("lastSyncedAt", contractjson.Invalid(err))
	}

	curRev, existingEnv, exists, err := loadSyncCoverageTx(tx, covID)
	if err != nil {
		return zero, err
	}

	var nextRev int64
	if exists {
		if curRev == math.MaxInt64 {
			return zero, contractjson.Invalid(errors.New("sync coverage revision exceeds maximum counter value"))
		}
		nextRev = curRev + 1
	} else {
		latestRev, histErr := storage.LatestRevision(tx, syncCoverageRevisionCollection, []string{covID})
		if histErr != nil {
			return zero, histErr
		}
		if latestRev == math.MaxInt64 {
			return zero, contractjson.Invalid(errors.New("sync coverage revision exceeds maximum counter value"))
		}
		nextRev = latestRev + 1
	}

	var existing SyncCoverage
	var existingWindows []DateRange
	outOfOrderBackfill := false
	if exists {
		existing = existingEnv.Payload
		existingWindows = slices.Clone(existing.CoveredWindows)
		if len(existingWindows) == 0 && existing.CoveredFrom != "" && existing.CoveredThrough != "" {
			existingWindows = []DateRange{{From: existing.CoveredFrom, Through: existing.CoveredThrough}}
		}
		existingLastSyncedTime, err := storage.ValidateRecordedAt(existing.LastSyncedAt)
		if err != nil {
			return zero, fmt.Errorf("invalid stored sync coverage lastSyncedAt: %w", err)
		}
		if reqLastSyncedTime.Before(existingLastSyncedTime) {
			if !req.AllowBackfill {
				return zero, contractjson.At("lastSyncedAt", fmt.Errorf("lastSyncedAt %s precedes existing lastSyncedAt %s (set allowBackfill=true to backfill historical windows)", req.LastSyncedAt, existing.LastSyncedAt))
			}
			outOfOrderBackfill = true
		}
	}

	nextPayload := SyncCoverage{
		ID:        covID,
		SourceID:  req.SourceID,
		Domain:    req.Domain,
		TargetRef: canonTargetRef,
	}

	if outOfOrderBackfill {
		mergedWindows := slices.Clone(existingWindows)
		if req.CoveredFrom != "" && req.CoveredThrough != "" {
			mergedWindows = append(mergedWindows, DateRange{From: req.CoveredFrom, Through: req.CoveredThrough})
		}
		mergedWindows, err = coalesceDateRanges(mergedWindows)
		if err != nil {
			return zero, err
		}
		gaps, unresolvedFailures, err := recomputeGapsAfterSuccess(mergedWindows, existing.Gaps)
		if err != nil {
			return zero, err
		}
		lastSuccess, err := maxRecordedAtTimestamp(existing.LastSuccessfulSyncAt, req.LastSyncedAt)
		if err != nil {
			return zero, err
		}

		nextPayload.Status = existing.Status
		nextPayload.CoveredWindows = mergedWindows
		if len(mergedWindows) > 0 {
			nextPayload.CoveredFrom = mergedWindows[0].From
			nextPayload.CoveredThrough = mergedWindows[len(mergedWindows)-1].Through
		}
		nextPayload.Gaps = gaps
		nextPayload.LastSyncedAt = existing.LastSyncedAt
		nextPayload.LastSuccessfulSyncAt = lastSuccess
		nextPayload.NewRecordCount = existing.NewRecordCount
		nextPayload.UnchangedRecordCount = existing.UnchangedRecordCount
		nextPayload.SourceDocID = existing.SourceDocID
		if nextPayload.SourceDocID == "" {
			nextPayload.SourceDocID = req.SourceDocID
		}

		switch existing.Status {
		case SyncCoverageStatusPartialFailure, SyncCoverageStatusUnavailable:
			nextPayload.ErrorCode = existing.ErrorCode
			nextPayload.ErrorMessage = existing.ErrorMessage
			nextPayload.ResumeCursor = existing.ResumeCursor
		case SyncCoverageStatusNoActivity:
			if len(unresolvedFailures) > 0 {
				nextPayload.ResumeCursor = existing.ResumeCursor
			}
		default:
			if len(unresolvedFailures) > 0 {
				nextPayload.ErrorCode = existing.ErrorCode
				nextPayload.ErrorMessage = existing.ErrorMessage
				nextPayload.ResumeCursor = existing.ResumeCursor
			}
		}
	} else {
		switch req.Status {
		case SyncCoverageStatusComplete, SyncCoverageStatusNoActivity:
			mergedWindows := slices.Clone(existingWindows)
			if req.CoveredFrom != "" && req.CoveredThrough != "" {
				mergedWindows = append(mergedWindows, DateRange{From: req.CoveredFrom, Through: req.CoveredThrough})
			}
			mergedWindows, err = coalesceDateRanges(mergedWindows)
			if err != nil {
				return zero, err
			}
			gaps, unresolvedFailures, err := recomputeGapsAfterSuccess(mergedWindows, existing.Gaps)
			if err != nil {
				return zero, err
			}
			lastSuccess, err := maxRecordedAtTimestamp(existing.LastSuccessfulSyncAt, req.LastSyncedAt)
			if err != nil {
				return zero, err
			}

			nextPayload.Status = req.Status
			nextPayload.CoveredWindows = mergedWindows
			if len(mergedWindows) > 0 {
				nextPayload.CoveredFrom = mergedWindows[0].From
				nextPayload.CoveredThrough = mergedWindows[len(mergedWindows)-1].Through
			}
			nextPayload.Gaps = gaps
			nextPayload.LastSyncedAt = req.LastSyncedAt
			nextPayload.LastSuccessfulSyncAt = lastSuccess
			nextPayload.NewRecordCount = req.NewRecordCount
			nextPayload.UnchangedRecordCount = req.UnchangedRecordCount
			nextPayload.SourceDocID = req.SourceDocID

			hasUnresolvedFailure := len(unresolvedFailures) > 0
			if req.Status == SyncCoverageStatusNoActivity {
				if req.ResumeCursor != "" {
					nextPayload.ResumeCursor = req.ResumeCursor
				} else if hasUnresolvedFailure {
					nextPayload.ResumeCursor = existing.ResumeCursor
				}
			} else {
				if hasUnresolvedFailure {
					nextPayload.ErrorCode = existing.ErrorCode
					nextPayload.ErrorMessage = existing.ErrorMessage
					if req.ResumeCursor != "" {
						nextPayload.ResumeCursor = req.ResumeCursor
					} else {
						nextPayload.ResumeCursor = existing.ResumeCursor
					}
				} else {
					nextPayload.ResumeCursor = req.ResumeCursor
				}
			}

		case SyncCoverageStatusPartialFailure, SyncCoverageStatusUnavailable:
			gaps := slices.Clone(existing.Gaps)
			if req.FailedWindowFrom != "" && req.FailedWindowThrough != "" {
				gaps, err = mergeFailureGapIntoGaps(existing.Gaps, CoverageGap{
					From:    req.FailedWindowFrom,
					Through: req.FailedWindowThrough,
					Reason:  string(req.Status),
				}, existingWindows)
				if err != nil {
					return zero, err
				}
			} else {
				gaps, err = coalesceCoverageGaps(gaps)
				if err != nil {
					return zero, err
				}
			}

			nextPayload.Status = req.Status
			nextPayload.CoveredWindows = existingWindows
			if len(existingWindows) > 0 {
				nextPayload.CoveredFrom = existingWindows[0].From
				nextPayload.CoveredThrough = existingWindows[len(existingWindows)-1].Through
			}
			nextPayload.Gaps = gaps
			nextPayload.LastSyncedAt = req.LastSyncedAt
			nextPayload.LastSuccessfulSyncAt = existing.LastSuccessfulSyncAt
			nextPayload.NewRecordCount = req.NewRecordCount
			nextPayload.UnchangedRecordCount = req.UnchangedRecordCount
			nextPayload.ErrorCode = req.ErrorCode
			nextPayload.ErrorMessage = req.ErrorMessage
			if req.ResumeCursor != "" {
				nextPayload.ResumeCursor = req.ResumeCursor
			} else {
				nextPayload.ResumeCursor = existing.ResumeCursor
			}
			nextPayload.SourceDocID = req.SourceDocID

		case SyncCoverageStatusStale:
			nextPayload.Status = SyncCoverageStatusStale
			nextPayload.CoveredWindows = existingWindows
			if len(existingWindows) > 0 {
				nextPayload.CoveredFrom = existingWindows[0].From
				nextPayload.CoveredThrough = existingWindows[len(existingWindows)-1].Through
			}
			nextPayload.Gaps = slices.Clone(existing.Gaps)
			nextPayload.LastSyncedAt = req.LastSyncedAt
			nextPayload.LastSuccessfulSyncAt = existing.LastSuccessfulSyncAt
			nextPayload.NewRecordCount = req.NewRecordCount
			nextPayload.UnchangedRecordCount = req.UnchangedRecordCount
			nextPayload.ErrorCode = req.ErrorCode
			nextPayload.ErrorMessage = req.ErrorMessage
			if req.ResumeCursor != "" {
				nextPayload.ResumeCursor = req.ResumeCursor
			} else {
				nextPayload.ResumeCursor = existing.ResumeCursor
			}
			nextPayload.SourceDocID = req.SourceDocID

		case SyncCoverageStatusUnsupported:
			nextPayload.Status = SyncCoverageStatusUnsupported
			nextPayload.CoveredWindows = existingWindows
			if len(existingWindows) > 0 {
				nextPayload.CoveredFrom = existingWindows[0].From
				nextPayload.CoveredThrough = existingWindows[len(existingWindows)-1].Through
			}
			nextPayload.Gaps = slices.Clone(existing.Gaps)
			nextPayload.LastSyncedAt = req.LastSyncedAt
			nextPayload.LastSuccessfulSyncAt = existing.LastSuccessfulSyncAt
			nextPayload.NewRecordCount = req.NewRecordCount
			nextPayload.UnchangedRecordCount = req.UnchangedRecordCount
			nextPayload.ErrorCode = req.ErrorCode
			nextPayload.ErrorMessage = req.ErrorMessage
			nextPayload.ResumeCursor = req.ResumeCursor
			nextPayload.SourceDocID = req.SourceDocID

		default:
			return zero, contractjson.At("status", fmt.Errorf("unsupported sync coverage status %q", req.Status))
		}
	}

	canonPayload, err := nextPayload.Canonical()
	if err != nil {
		return zero, err
	}

	effectiveAt := req.EffectiveAt
	if effectiveAt == "" {
		effectiveAt = reqLastSyncedTime.UTC().Format("2006-01-02")
	}
	now = normalizeTxNow(now)
	env := VersionedEnvelope[SyncCoverage]{
		SchemaVersion: SyncCoverageSchemaVersion,
		Revision:      RevisionFromInt64(nextRev),
		Status:        EnvelopeStatusActive,
		EffectiveAt:   effectiveAt,
		RecordedAt:    now.Format(time.RFC3339Nano),
		ActorEntityID: req.ActorEntityID,
		SourceDocID:   req.SourceDocID,
		ProposalID:    req.ProposalID,
		Payload:       canonPayload,
	}
	currentBytes, payloadRaw, err := encodeSyncCoverageCurrentRecord(env, nextRev)
	if err != nil {
		return zero, err
	}
	return preparedSyncCoverage{
		covID:        covID,
		nextRev:      nextRev,
		effectiveAt:  effectiveAt,
		recordedAt:   now,
		env:          env,
		currentBytes: currentBytes,
		payloadRaw:   payloadRaw,
	}, nil
}

// recordSyncCoverageTx records one SyncCoverage watermark update inside an
// existing write transaction so callers (including RecordSyncCoverage and
// atomic IngestNormalizedBatch coverageUpdate composition) share one
// transactional implementation.
func recordSyncCoverageTx(ctx context.Context, tx household.Writer, req RecordSyncCoverageRequest) (VersionedEnvelope[SyncCoverage], error) {
	return recordSyncCoverageAtTx(ctx, tx, time.Now().UTC(), req)
}

func recordSyncCoverageAtTx(ctx context.Context, tx household.Writer, now time.Time, req RecordSyncCoverageRequest) (VersionedEnvelope[SyncCoverage], error) {
	var zero VersionedEnvelope[SyncCoverage]
	if tx == nil {
		return zero, contractjson.Invalid(errors.New("household writer is required"))
	}
	prep, err := prepareSyncCoverageTx(ctx, tx, now, req)
	if err != nil {
		return zero, err
	}
	if err := storage.WriteDual(tx, storage.DualWriteRequest{
		CurrentCollection:  syncCoverageCollection,
		RevisionCollection: syncCoverageRevisionCollection,
		EntityParts:        []string{prep.covID},
		CurrentValue:       prep.currentBytes,
		SchemaVersion:      SyncCoverageSchemaVersion,
		Revision:           prep.nextRev,
		EffectiveAt:        prep.effectiveAt,
		RecordedAt:         prep.recordedAt,
		ActorEntityID:      req.ActorEntityID,
		SourceDocID:        req.SourceDocID,
		ProposalID:         req.ProposalID,
		Payload:            prep.payloadRaw,
	}); err != nil {
		return zero, err
	}
	return prep.env, nil
}

// RecordSyncCoverage durably records one per-source/per-domain/per-target
// SyncCoverage watermark update in one atomic C0 dual-write transaction over
// v1/synccoverage and append-only v1/synccoveragerev.
func (h *Household) RecordSyncCoverage(ctx context.Context, req RecordSyncCoverageRequest) (VersionedEnvelope[SyncCoverage], error) {
	if err := req.Validate(); err != nil {
		return VersionedEnvelope[SyncCoverage]{}, err
	}
	if err := validateRecordSyncCoverageAllowBackfill(req); err != nil {
		return VersionedEnvelope[SyncCoverage]{}, err
	}
	return transaction(ctx, h.db.Update, func(tx household.Writer) (VersionedEnvelope[SyncCoverage], error) {
		return recordSyncCoverageAtTx(ctx, tx, time.Now().UTC(), req)
	})
}

type coverageEvalTupleKey struct {
	sourceID  string
	domain    DataSourceDomain
	targetRef SourceTargetRef
}

type targetDomainRollupKey struct {
	targetRef SourceTargetRef
	domain    DataSourceDomain
}

type pendingTargetSummary struct {
	count    int
	netCents int64
}

// AssessSourceCoverage evaluates freshness, exact calendar-day cutoffs,
// window completeness gaps, all 8 EffectiveCoverageStatus states, paused
// flags, multi-source TargetCoverageSummary rollups, pending SourceRecord
// counts/net amounts, and read-only unbound canonical household targets in one
// read-only store snapshot.
func (h *Household) AssessSourceCoverage(ctx context.Context, req AssessSourceCoverageRequest) (AssessSourceCoverageResult, error) {
	canonReq, err := req.Canonical()
	if err != nil {
		return AssessSourceCoverageResult{}, err
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) (AssessSourceCoverageResult, error) {
		return assessSourceCoverageTx(ctx, tx, canonReq)
	})
}

func assessSourceCoverageTx(ctx context.Context, tx household.Reader, req AssessSourceCoverageRequest) (AssessSourceCoverageResult, error) {
	if tx == nil {
		return AssessSourceCoverageResult{}, contractjson.Invalid(errors.New("household reader is required"))
	}
	if err := ctx.Err(); err != nil {
		return AssessSourceCoverageResult{}, err
	}

	evaluatedAt := req.EvaluatedAt
	if evaluatedAt == "" {
		evaluatedAt = req.AsOf + "T23:59:59Z"
	}
	includeUnbound := true
	if req.IncludeUnboundTargets != nil {
		includeUnbound = *req.IncludeUnboundTargets
	}

	sourceFilter := make(map[string]struct{}, len(req.SourceIDs))
	for _, id := range req.SourceIDs {
		sourceFilter[id] = struct{}{}
	}
	targetFilter := make(map[SourceTargetRef]struct{}, len(req.TargetRefs))
	for _, ref := range req.TargetRefs {
		targetFilter[ref] = struct{}{}
	}
	domainFilter := make(map[DataSourceDomain]struct{}, len(req.Domains))
	for _, d := range req.Domains {
		domainFilter[d] = struct{}{}
	}

	matchesSource := func(id string) bool {
		if len(sourceFilter) == 0 {
			return true
		}
		_, ok := sourceFilter[id]
		return ok
	}
	matchesTarget := func(ref SourceTargetRef) bool {
		if len(targetFilter) == 0 {
			return true
		}
		_, ok := targetFilter[ref]
		return ok
	}
	matchesDomain := func(d DataSourceDomain) bool {
		if len(domainFilter) == 0 {
			return true
		}
		_, ok := domainFilter[d]
		return ok
	}

	activeSources, err := listActiveDataSourcesTx(tx)
	if err != nil {
		return AssessSourceCoverageResult{}, err
	}
	sourcesByID := make(map[string]DataSource, len(activeSources))
	boundTargets := make(map[SourceTargetRef]struct{})
	for _, env := range activeSources {
		ds := env.Payload
		sourcesByID[ds.ID] = ds
		for _, b := range ds.Bindings {
			boundTargets[b.TargetRef] = struct{}{}
		}
	}

	activeCoverages, err := listActiveSyncCoveragesTx(tx)
	if err != nil {
		return AssessSourceCoverageResult{}, err
	}
	coverageByTuple := make(map[coverageEvalTupleKey]SyncCoverage, len(activeCoverages))
	for _, env := range activeCoverages {
		c := env.Payload
		coverageByTuple[coverageEvalTupleKey{
			sourceID:  c.SourceID,
			domain:    c.Domain,
			targetRef: c.TargetRef,
		}] = c
	}

	activeRecords, err := listActiveSourceRecordsTx(tx)
	if err != nil {
		return AssessSourceCoverageResult{}, err
	}
	pendingByTargetDomain := make(map[targetDomainRollupKey]pendingTargetSummary)
	for _, env := range activeRecords {
		rec := env.Payload
		if rec.LifecycleState != SourceRecordStatePending {
			continue
		}
		k := targetDomainRollupKey{targetRef: rec.TargetRef, domain: rec.Domain}
		summary := pendingByTargetDomain[k]
		summary.count++
		if rec.Amount != nil {
			summary.netCents += rec.Amount.Cents()
		}
		pendingByTargetDomain[k] = summary
	}

	evalTuples := make(map[coverageEvalTupleKey]struct{})

	// 1. Add all declared bindings and global domains for active sources matching filters.
	for _, env := range activeSources {
		ds := env.Payload
		if !matchesSource(ds.ID) {
			continue
		}
		for _, b := range ds.Bindings {
			if !matchesTarget(b.TargetRef) {
				continue
			}
			for _, d := range b.SupportedDomains {
				if !matchesDomain(d) {
					continue
				}
				evalTuples[coverageEvalTupleKey{
					sourceID:  ds.ID,
					domain:    d,
					targetRef: b.TargetRef,
				}] = struct{}{}
			}
		}
		for _, d := range ds.SupportedDomains {
			if !d.IsGlobal() {
				continue
			}
			if !matchesDomain(d) || !matchesTarget("") {
				continue
			}
			evalTuples[coverageEvalTupleKey{
				sourceID:  ds.ID,
				domain:    d,
				targetRef: "",
			}] = struct{}{}
		}
	}

	// 2. Include stored SyncCoverage records for active sources (e.g., explicit
	// unsupported records, previously synced removed domains, or source-wide
	// watermarks without per-target bindings).
	for _, env := range activeCoverages {
		c := env.Payload
		ds, ok := sourcesByID[c.SourceID]
		if !ok {
			continue
		}
		if !matchesSource(c.SourceID) || !matchesDomain(c.Domain) || !matchesTarget(c.TargetRef) {
			continue
		}
		if c.TargetRef.IsEmpty() && !c.Domain.IsGlobal() && c.Status != SyncCoverageStatusUnsupported {
			// Avoid duplicating a source-wide fallback record when per-target
			// bindings for (source, domain) are already enumerated.
			hasBoundTargetForDomain := false
			for _, b := range ds.Bindings {
				if slices.Contains(b.SupportedDomains, c.Domain) {
					hasBoundTargetForDomain = true
					break
				}
			}
			if hasBoundTargetForDomain {
				continue
			}
		}
		evalTuples[coverageEvalTupleKey{
			sourceID:  c.SourceID,
			domain:    c.Domain,
			targetRef: c.TargetRef,
		}] = struct{}{}
	}

	// 3. When the caller explicitly asks about specific domain(s) on specific
	// targetRef(s) or sourceId(s) that do not support those domain(s), surface
	// deterministic "unsupported" entries rather than silently omitting them.
	if len(domainFilter) > 0 && (len(targetFilter) > 0 || len(sourceFilter) > 0) {
		for _, env := range activeSources {
			ds := env.Payload
			if !matchesSource(ds.ID) {
				continue
			}
			for _, d := range req.Domains {
				if d.IsGlobal() {
					if len(targetFilter) == 0 && len(sourceFilter) > 0 && !slices.Contains(ds.SupportedDomains, d) {
						evalTuples[coverageEvalTupleKey{
							sourceID:  ds.ID,
							domain:    d,
							targetRef: "",
						}] = struct{}{}
					}
					continue
				}
				matchedAnyBinding := false
				for _, b := range ds.Bindings {
					if !matchesTarget(b.TargetRef) {
						continue
					}
					matchedAnyBinding = true
					if !slices.Contains(ds.SupportedDomains, d) || !slices.Contains(b.SupportedDomains, d) {
						evalTuples[coverageEvalTupleKey{
							sourceID:  ds.ID,
							domain:    d,
							targetRef: b.TargetRef,
						}] = struct{}{}
					}
				}
				if !matchedAnyBinding && len(targetFilter) == 0 && len(sourceFilter) > 0 && !slices.Contains(ds.SupportedDomains, d) {
					evalTuples[coverageEvalTupleKey{
						sourceID:  ds.ID,
						domain:    d,
						targetRef: "",
					}] = struct{}{}
				}
			}
		}
	}

	sortedTuples := make([]coverageEvalTupleKey, 0, len(evalTuples))
	for k := range evalTuples {
		sortedTuples = append(sortedTuples, k)
	}
	slices.SortFunc(sortedTuples, func(a, b coverageEvalTupleKey) int {
		if c := strings.Compare(a.sourceID, b.sourceID); c != 0 {
			return c
		}
		if c := strings.Compare(string(a.domain), string(b.domain)); c != 0 {
			return c
		}
		return CompareSourceTargetRef(a.targetRef, b.targetRef)
	})

	sourceCoverages := make([]SourceDomainCoverage, 0, len(sortedTuples))
	for _, tuple := range sortedTuples {
		ds := sourcesByID[tuple.sourceID]
		cov, hasCov := coverageByTuple[tuple]
		if !hasCov && !tuple.targetRef.IsEmpty() {
			if wideCov, ok := coverageByTuple[coverageEvalTupleKey{
				sourceID:  tuple.sourceID,
				domain:    tuple.domain,
				targetRef: "",
			}]; ok {
				cov = wideCov
				hasCov = true
			}
		}
		sc, err := evaluateSourceDomainCoverage(ds, tuple.domain, tuple.targetRef, cov, hasCov, req.AsOf, req.WindowFrom, req.WindowThrough)
		if err != nil {
			return AssessSourceCoverageResult{}, err
		}
		sourceCoverages = append(sourceCoverages, sc)
	}

	// Group evaluated source coverages into deterministic TargetCoverageSummary rollups.
	byTargetDomain := make(map[targetDomainRollupKey][]SourceDomainCoverage)
	for _, sc := range sourceCoverages {
		k := targetDomainRollupKey{targetRef: sc.TargetRef, domain: sc.Domain}
		byTargetDomain[k] = append(byTargetDomain[k], sc)
	}
	targetKeys := make([]targetDomainRollupKey, 0, len(byTargetDomain))
	for k := range byTargetDomain {
		targetKeys = append(targetKeys, k)
	}
	slices.SortFunc(targetKeys, func(a, b targetDomainRollupKey) int {
		if c := CompareSourceTargetRef(a.targetRef, b.targetRef); c != 0 {
			return c
		}
		return strings.Compare(string(a.domain), string(b.domain))
	})

	targets := make([]TargetCoverageSummary, 0, len(targetKeys))
	var topWarnings []string
	seenTopWarnings := make(map[string]struct{})
	for _, k := range targetKeys {
		summary := buildTargetCoverageSummary(k.targetRef, k.domain, byTargetDomain[k], pendingByTargetDomain[k])
		targets = append(targets, summary)
		for _, w := range summary.Warnings {
			if _, dup := seenTopWarnings[w]; !dup {
				seenTopWarnings[w] = struct{}{}
				topWarnings = append(topWarnings, w)
			}
		}
	}
	slices.Sort(topWarnings)

	ready := len(targets) > 0
	for _, t := range targets {
		if !t.Ready {
			ready = false
			break
		}
	}

	var unboundTargets []UnboundTargetSummary
	if includeUnbound {
		unboundTargets, err = collectUnboundCanonicalTargetsTx(ctx, tx, boundTargets, targetFilter)
		if err != nil {
			return AssessSourceCoverageResult{}, err
		}
	}

	return AssessSourceCoverageResult{
		AsOf:           req.AsOf,
		EvaluatedAt:    evaluatedAt,
		WindowFrom:     req.WindowFrom,
		WindowThrough:  req.WindowThrough,
		Ready:          ready,
		Sources:        sourceCoverages,
		Targets:        targets,
		UnboundTargets: unboundTargets,
		Warnings:       topWarnings,
	}, nil
}

func evaluateSourceDomainCoverage(
	ds DataSource,
	domain DataSourceDomain,
	targetRef SourceTargetRef,
	cov SyncCoverage,
	hasCov bool,
	asOf string,
	windowFrom string,
	windowThrough string,
) (SourceDomainCoverage, error) {
	var binding *AccountSourceBinding
	if !targetRef.IsEmpty() {
		for i := range ds.Bindings {
			if ds.Bindings[i].TargetRef == targetRef {
				b := cloneAccountSourceBinding(ds.Bindings[i])
				binding = &b
				break
			}
		}
	}

	supported := slices.Contains(ds.SupportedDomains, domain)
	if supported && !targetRef.IsEmpty() {
		supported = binding != nil && slices.Contains(binding.SupportedDomains, domain)
	}

	authorityRank := 0
	if supported {
		if domain.IsGlobal() {
			authorityRank = DataSourceMaxAuthorityRank
			if pol, ok := ds.DomainPolicies[domain]; ok && pol.GlobalAuthorityRank != nil {
				authorityRank = *pol.GlobalAuthorityRank
			}
		} else if binding != nil {
			authorityRank = binding.DomainAuthority[domain]
		}
	}

	maxStaleDays := effectiveDataSourceMaxStaleDays(ds, binding, domain)
	valuationPolicy := effectiveDataSourceValuationPolicy(ds, binding, domain)

	out := SourceDomainCoverage{
		SourceID:        ds.ID,
		SourceName:      ds.Name,
		Domain:          domain,
		TargetRef:       targetRef,
		AuthorityRank:   authorityRank,
		ValuationPolicy: valuationPolicy,
		Paused:          ds.Paused,
		MaxStaleDays:    maxStaleDays,
	}

	if hasCov {
		out.StoredStatus = cov.Status
		out.CoveredFrom = cov.CoveredFrom
		out.CoveredThrough = cov.CoveredThrough
		out.CoveredWindows = slices.Clone(cov.CoveredWindows)
		out.LastSyncedAt = cov.LastSyncedAt
		out.LastSuccessfulSyncAt = cov.LastSuccessfulSyncAt
		out.ErrorCode = cov.ErrorCode
		out.ErrorMessage = cov.ErrorMessage
		out.ResumeCursor = cov.ResumeCursor
		out.SourceDocID = cov.SourceDocID
	}

	// Level 1: Domain not in source/binding SupportedDomains or stored unsupported.
	if !supported || (hasCov && cov.Status == SyncCoverageStatusUnsupported) {
		out.EffectiveStatus = EffectiveCoverageUnsupported
		out.Fresh = false
		out.Ready = false
		out.RequiresAttention = false
		return out, nil
	}

	// Level 3 (with Level 2 paused overlay applied below): No SyncCoverage record exists.
	if !hasCov {
		out.EffectiveStatus = EffectiveCoverageNeverSynced
		out.Fresh = false
		out.Ready = false
		out.RequiresAttention = !ds.Paused
		return out, nil
	}

	// Compute stalenessDays = max(0, calendarDays(anchorDate, asOf)) where
	// anchorDate = coveredThrough (or UTCDate(lastSuccessfulSyncAt) if non-windowed).
	anchorDate := ""
	if cov.CoveredThrough != "" {
		anchorDate = cov.CoveredThrough
	} else if cov.LastSuccessfulSyncAt != "" {
		t, err := storage.ValidateRecordedAt(cov.LastSuccessfulSyncAt)
		if err != nil {
			return SourceDomainCoverage{}, fmt.Errorf("invalid stored lastSuccessfulSyncAt: %w", err)
		}
		anchorDate = t.UTC().Format("2006-01-02")
	}
	freshByDate := false
	if anchorDate != "" {
		days, err := syncCalendarDaysBetween(anchorDate, asOf)
		if err != nil {
			return SourceDomainCoverage{}, err
		}
		if days < 0 {
			days = 0
		}
		out.StalenessDays = &days
		freshByDate = days <= maxStaleDays
	}

	// Compute uncovered gaps against requested [windowFrom, windowThrough] (if
	// supplied) or against internal window range + stored uncovered failure gaps.
	coveredWindows := cov.CoveredWindows
	if len(coveredWindows) == 0 && cov.CoveredFrom != "" && cov.CoveredThrough != "" {
		coveredWindows = []DateRange{{From: cov.CoveredFrom, Through: cov.CoveredThrough}}
	}
	uncoveredGaps, err := evaluateUncoveredGaps(coveredWindows, cov.Gaps, windowFrom, windowThrough)
	if err != nil {
		return SourceDomainCoverage{}, err
	}
	out.Gaps = uncoveredGaps

	// Apply strict Levels 4..9 precedence.
	switch {
	case cov.Status == SyncCoverageStatusUnavailable:
		// Level 4: Stored unavailable.
		out.EffectiveStatus = EffectiveCoverageUnavailable
		out.Fresh = false
		out.Ready = false

	case cov.Status == SyncCoverageStatusPartialFailure:
		// Level 5: Stored partial_failure.
		out.EffectiveStatus = EffectiveCoveragePartialFailure
		out.Fresh = false
		out.Ready = false

	case len(uncoveredGaps) > 0:
		// Level 6: Requested [windowFrom, windowThrough] (or internal window range) has uncovered gaps.
		out.EffectiveStatus = EffectiveCoverageIncompleteHistory
		out.Fresh = freshByDate && cov.Status != SyncCoverageStatusStale
		out.Ready = false

	case cov.Status == SyncCoverageStatusStale || !freshByDate:
		// Level 7: stalenessDays > maxStaleDays or stored stale.
		out.EffectiveStatus = EffectiveCoverageStale
		out.Fresh = false
		out.Ready = false

	case cov.Status == SyncCoverageStatusNoActivity:
		// Level 8: Stored no_activity within freshness cutoff.
		out.EffectiveStatus = EffectiveCoverageNoActivity
		out.Fresh = true
		out.Ready = true

	case cov.Status == SyncCoverageStatusComplete:
		// Level 9: Stored complete within freshness cutoff.
		out.EffectiveStatus = EffectiveCoverageComplete
		out.Fresh = true
		out.Ready = true

	default:
		out.EffectiveStatus = EffectiveCoverageUnsupported
		out.Fresh = false
		out.Ready = false
	}

	// Level 2 overlay: Paused source surfaces paused=true alongside underlying
	// status and is never ready.
	if ds.Paused {
		out.Ready = false
		out.RequiresAttention = false
	} else {
		out.RequiresAttention = !out.Ready && out.EffectiveStatus != EffectiveCoverageUnsupported
	}

	return out, nil
}

func evaluateUncoveredGaps(coveredWindows []DateRange, storedGaps []CoverageGap, windowFrom, windowThrough string) ([]CoverageGap, error) {
	failureGaps := filterFailureGaps(storedGaps)
	if windowFrom != "" && windowThrough != "" {
		uncovered, err := subtractDateRanges(DateRange{From: windowFrom, Through: windowThrough}, coveredWindows)
		if err != nil {
			return nil, err
		}
		return annotateUncoveredWithFailureGaps(uncovered, failureGaps)
	}
	gaps, _, err := recomputeGapsAfterSuccess(coveredWindows, storedGaps)
	if err != nil {
		return nil, err
	}
	return gaps, nil
}

func buildTargetCoverageSummary(
	targetRef SourceTargetRef,
	domain DataSourceDomain,
	sources []SourceDomainCoverage,
	pending pendingTargetSummary,
) TargetCoverageSummary {
	ordered := slices.Clone(sources)
	slices.SortFunc(ordered, func(a, b SourceDomainCoverage) int {
		aSupp := a.EffectiveStatus != EffectiveCoverageUnsupported
		bSupp := b.EffectiveStatus != EffectiveCoverageUnsupported
		if aSupp != bSupp {
			if aSupp {
				return -1
			}
			return 1
		}
		aRanked := a.AuthorityRank > 0
		bRanked := b.AuthorityRank > 0
		if aRanked != bRanked {
			if aRanked {
				return -1
			}
			return 1
		}
		if c := cmp.Compare(a.AuthorityRank, b.AuthorityRank); c != 0 {
			return c
		}
		return strings.Compare(a.SourceID, b.SourceID)
	})

	summary := TargetCoverageSummary{
		TargetRef:    targetRef,
		Domain:       domain,
		PendingCount: pending.count,
	}
	if pending.count > 0 || domain == DataSourceDomainTransactions {
		net := USDFromCents(pending.netCents)
		summary.PendingNetAmount = &net
	}

	var authoritative *SourceDomainCoverage
	var satisfiedBy *SourceDomainCoverage
	var degraded []string
	seenDegraded := make(map[string]struct{})

	for i := range ordered {
		s := &ordered[i]
		isSupp := s.EffectiveStatus != EffectiveCoverageUnsupported
		if isSupp && authoritative == nil {
			authoritative = s
		}
		if isSupp && s.Ready && satisfiedBy == nil {
			satisfiedBy = s
		}
		if isSupp && !s.Ready {
			if _, dup := seenDegraded[s.SourceID]; !dup {
				seenDegraded[s.SourceID] = struct{}{}
				degraded = append(degraded, s.SourceID)
			}
		}
	}
	slices.Sort(degraded)
	summary.DegradedSources = degraded

	if authoritative != nil {
		summary.AuthoritativeSourceID = authoritative.SourceID
		summary.AuthoritativeSourceFresh = !authoritative.Paused && authoritative.Fresh && authoritative.EffectiveStatus != EffectiveCoverageUnsupported
	}

	var warnings []string
	if satisfiedBy != nil {
		summary.Ready = true
		summary.Fresh = true
		summary.EffectiveStatus = satisfiedBy.EffectiveStatus
		summary.SatisfiedBySourceID = satisfiedBy.SourceID
		for i := range ordered {
			s := &ordered[i]
			if s.EffectiveStatus == EffectiveCoverageUnsupported || s.Ready {
				continue
			}
			if s.AuthorityRank <= 0 || satisfiedBy.AuthorityRank <= 0 || s.AuthorityRank >= satisfiedBy.AuthorityRank {
				continue
			}
			warnings = append(warnings, higherAuthorityWarning(s))
		}
	} else {
		summary.Ready = false
		rep := authoritative
		if rep == nil && len(ordered) > 0 {
			rep = &ordered[0]
		}
		if rep != nil {
			summary.EffectiveStatus = rep.EffectiveStatus
			if rep.Paused {
				summary.Fresh = false
				warnings = append(warnings, "source_paused:"+rep.SourceID)
			} else {
				summary.Fresh = rep.Fresh
			}
			summary.Gaps = slices.Clone(rep.Gaps)
		} else {
			summary.EffectiveStatus = EffectiveCoverageNeverSynced
		}
	}
	slices.Sort(warnings)
	summary.Warnings = warnings
	return summary
}

func higherAuthorityWarning(s *SourceDomainCoverage) string {
	switch {
	case s.EffectiveStatus == EffectiveCoverageStale:
		return "higher_authority_source_stale:" + s.SourceID
	case s.Paused:
		return "higher_authority_source_paused:" + s.SourceID
	case !s.Fresh && s.EffectiveStatus == EffectiveCoverageNeverSynced:
		return "higher_authority_source_never_synced:" + s.SourceID
	default:
		return fmt.Sprintf("higher_authority_source_%s:%s", s.EffectiveStatus, s.SourceID)
	}
}

// collectUnboundCanonicalTargetsTx enumerates active canonical household
// targets across all 8 SourceTargetKind domains (bank, card, account, loan,
// property, other, grant, entity) that have zero active DataSource bindings.
func collectUnboundCanonicalTargetsTx(
	ctx context.Context,
	tx household.Reader,
	boundTargets map[SourceTargetRef]struct{},
	targetFilter map[SourceTargetRef]struct{},
) ([]UnboundTargetSummary, error) {
	candidates := make(map[SourceTargetRef]string)
	addCandidate := func(kind SourceTargetKind, rawID, name string) error {
		ref, err := FormatSourceTargetRef(kind, rawID)
		if err != nil {
			return err
		}
		if _, bound := boundTargets[ref]; bound {
			return nil
		}
		if len(targetFilter) > 0 {
			if _, ok := targetFilter[ref]; !ok {
				return nil
			}
		}
		if existing, exists := candidates[ref]; !exists || (existing == "" && name != "") {
			candidates[ref] = name
		}
		return nil
	}

	// 1. Budget-backed targets: bank:*, card:*, loan:*
	budgetPlan, err := budget.Records(ctx, tx)
	if err != nil {
		return nil, err
	}
	for _, p := range budgetPlan.BankPostings {
		if budget.ValidEnvelopeID(p.Destination) {
			if err := addCandidate(SourceTargetBank, p.Destination, p.Destination); err != nil {
				return nil, err
			}
		}
	}
	for _, b := range budgetPlan.BankLedgerBalances {
		if budget.ValidEnvelopeID(b.Destination) {
			if err := addCandidate(SourceTargetBank, b.Destination, b.Destination); err != nil {
				return nil, err
			}
		}
	}
	for _, r := range budgetPlan.BankCloses {
		if budget.ValidEnvelopeID(r.Destination) {
			if err := addCandidate(SourceTargetBank, r.Destination, r.Destination); err != nil {
				return nil, err
			}
		}
	}
	for _, c := range budgetPlan.Cards {
		if err := addCandidate(SourceTargetCard, c.ID, c.Name); err != nil {
			return nil, err
		}
	}
	for _, loan := range budgetPlan.LenderLoans {
		if loan.Archived {
			continue
		}
		if err := addCandidate(SourceTargetLoan, loan.ID, loan.ID); err != nil {
			return nil, err
		}
	}

	// 2. Investment accounts (account:*)
	if err := scanInvestmentAccounts(tx, func(detail InvestmentAccountDetail) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if detail.Account.Archived {
			return nil
		}
		return addCandidate(SourceTargetAccount, detail.Account.ID, detail.Account.Name)
	}); err != nil {
		return nil, err
	}

	// 3. Real estate properties (property:*)
	propRows, err := storage.Scan(tx, realEstateCollection)
	if err != nil {
		return nil, err
	}
	for _, row := range propRows {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if len(row.Parts) != 1 || row.Parts[0] == "" {
			return nil, fmt.Errorf("corrupt real_estate_property key %v", row.Parts)
		}
		var stored realEstateStoredRecord
		if err := json.Unmarshal(row.Value, &stored); err != nil {
			return nil, err
		}
		rec, err := stored.decode(row.Parts[0])
		if err != nil {
			return nil, err
		}
		if rec.Property.Archived {
			continue
		}
		if err := addCandidate(SourceTargetProperty, rec.Property.ID, rec.Property.Name); err != nil {
			return nil, err
		}
	}

	// 4. Other assets (other:*)
	otherAssets, err := listActiveOtherAssetsTx(tx, "")
	if err != nil {
		return nil, err
	}
	for _, env := range otherAssets {
		if err := addCandidate(SourceTargetOther, env.Payload.ID, env.Payload.Name); err != nil {
			return nil, err
		}
	}

	// 5. Equity grants (grant:*)
	grantRows, err := storage.Scan(tx, equityGrantCollection)
	if err != nil {
		return nil, err
	}
	for _, row := range grantRows {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if len(row.Parts) != 1 || row.Parts[0] == "" {
			return nil, fmt.Errorf("corrupt equity_grant key %v", row.Parts)
		}
		var stored equityGrantStoredRecord
		if err := json.Unmarshal(row.Value, &stored); err != nil {
			return nil, err
		}
		rec, err := stored.decode(row.Parts[0])
		if err != nil {
			return nil, err
		}
		if rec.Grant.Archived {
			continue
		}
		grantName := rec.Grant.Symbol
		if rec.Grant.Employer != "" {
			grantName = rec.Grant.Employer + " " + rec.Grant.Symbol
		}
		if err := addCandidate(SourceTargetGrant, rec.Grant.ID, grantName); err != nil {
			return nil, err
		}
	}

	// 6. Household entities (entity:*)
	entityRows, err := storage.Scan(tx, householdEntityCollection)
	if err != nil {
		return nil, err
	}
	for _, row := range entityRows {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if len(row.Parts) != 1 || row.Parts[0] == "" {
			return nil, fmt.Errorf("corrupt household_entity key %v", row.Parts)
		}
		_, env, err := decodeOwnershipStoredEnvelope[HouseholdEntity](row.Value)
		if err != nil {
			return nil, err
		}
		if env.Status != EnvelopeStatusActive {
			continue
		}
		if err := addCandidate(SourceTargetEntity, env.Payload.ID, env.Payload.DisplayName); err != nil {
			return nil, err
		}
	}

	if len(candidates) == 0 {
		return nil, nil
	}
	out := make([]UnboundTargetSummary, 0, len(candidates))
	for ref, name := range candidates {
		out = append(out, UnboundTargetSummary{
			TargetRef: ref,
			Name:      name,
		})
	}
	slices.SortFunc(out, func(a, b UnboundTargetSummary) int {
		return CompareSourceTargetRef(a.TargetRef, b.TargetRef)
	})
	return out, nil
}
