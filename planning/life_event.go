package planning

import (
	"bytes"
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
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

func decodeHouseholdLifeEventStoredEnvelope(rawRow []byte) (int64, VersionedEnvelope[HouseholdLifeEvent], error) {
	var zero VersionedEnvelope[HouseholdLifeEvent]
	var stored storage.RevisionRecord
	if err := json.Unmarshal(rawRow, &stored); err != nil {
		return 0, zero, fmt.Errorf("decode stored household life event record: %w", err)
	}
	if stored.Revision <= 0 {
		return 0, zero, errors.New("invalid stored household life event record revision")
	}
	env, err := DecodeVersioned[HouseholdLifeEvent]([]byte(stored.Envelope), HouseholdLifeEventSchemaVersion, nil)
	if err != nil {
		return 0, zero, err
	}
	if env.Revision != RevisionFromInt64(stored.Revision) {
		return 0, zero, fmt.Errorf("stored household life event revision %d does not match envelope revision %q", stored.Revision, env.Revision)
	}
	return stored.Revision, env, nil
}

func encodeHouseholdLifeEventCurrentRecord(env VersionedEnvelope[HouseholdLifeEvent], rev int64) ([]byte, json.RawMessage, error) {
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

func readActiveLifeEvent(tx household.Reader, id string) (int64, VersionedEnvelope[HouseholdLifeEvent], error) {
	var zero VersionedEnvelope[HouseholdLifeEvent]
	raw, err := tx.Get(storage.K(householdLifeEventCollection, id))
	if err != nil {
		if errors.Is(err, household.ErrNotFound) {
			return 0, zero, errNotFound(fmt.Sprintf("household life event %q not found", id))
		}
		return 0, zero, err
	}
	rev, env, err := decodeHouseholdLifeEventStoredEnvelope(raw)
	if err != nil {
		return 0, zero, err
	}
	if env.Status != EnvelopeStatusActive {
		return 0, zero, errNotFound(fmt.Sprintf("household life event %q not found", id))
	}
	if env.Payload.ID != id {
		return 0, zero, fmt.Errorf("stored household life event payload id %q does not match key %q", env.Payload.ID, id)
	}
	canon, err := env.Payload.Canonical()
	if err != nil {
		return 0, zero, fmt.Errorf("invalid stored household life event payload: %w", err)
	}
	env.Payload = canon
	return rev, env, nil
}

func readActiveLifeEventsTx(tx household.Reader) ([]VersionedEnvelope[HouseholdLifeEvent], error) {
	if tx == nil {
		return nil, contractjson.Invalid(errors.New("household reader is required"))
	}
	rows, err := storage.Scan(tx, householdLifeEventCollection)
	if err != nil {
		return nil, err
	}
	out := make([]VersionedEnvelope[HouseholdLifeEvent], 0, len(rows))
	for _, row := range rows {
		_, env, err := decodeHouseholdLifeEventStoredEnvelope(row.Value)
		if err != nil {
			return nil, err
		}
		if env.Status != EnvelopeStatusActive {
			continue
		}
		if len(row.Parts) != 1 || env.Payload.ID != row.Parts[0] {
			return nil, fmt.Errorf("stored household life event payload id %q does not match key %v", env.Payload.ID, row.Parts)
		}
		canon, err := env.Payload.Canonical()
		if err != nil {
			return nil, fmt.Errorf("invalid stored household life event payload: %w", err)
		}
		env.Payload = canon
		out = append(out, env)
	}
	slices.SortFunc(out, func(a, b VersionedEnvelope[HouseholdLifeEvent]) int {
		return strings.Compare(a.Payload.ID, b.Payload.ID)
	})
	return out, nil
}

func listAllLifeEventsTx(tx household.Reader) ([]VersionedEnvelope[HouseholdLifeEvent], error) {
	active, err := readActiveLifeEventsTx(tx)
	if err != nil {
		return nil, err
	}
	activeIDs := make(map[string]struct{}, len(active))
	for _, env := range active {
		activeIDs[env.Payload.ID] = struct{}{}
	}

	revRows, err := tx.Scan(householdLifeEventRevisionCollection, household.ScanOptions{})
	if err != nil {
		return nil, err
	}
	type latestRecord struct {
		rev int64
		env VersionedEnvelope[HouseholdLifeEvent]
	}
	archivedLatest := make(map[string]latestRecord)
	for _, row := range revRows {
		if len(row.Parts) != 2 {
			return nil, fmt.Errorf("invalid stored household life event revision key %v", row.Parts)
		}
		keyRev, err := storage.ParseRevisionKey(row.Parts[1])
		if err != nil {
			return nil, fmt.Errorf("invalid stored household life event revision key %v: %w", row.Parts, err)
		}
		rev, env, err := decodeHouseholdLifeEventStoredEnvelope(row.Value)
		if err != nil {
			return nil, err
		}
		if rev != keyRev {
			return nil, fmt.Errorf("stored household life event revision %d does not match key revision %d", rev, keyRev)
		}
		id := row.Parts[0]
		if env.Payload.ID != id {
			return nil, fmt.Errorf("stored household life event revision payload id %q does not match key %q", env.Payload.ID, id)
		}
		if _, isActive := activeIDs[id]; isActive {
			continue
		}
		canon, err := env.Payload.Canonical()
		if err != nil {
			return nil, fmt.Errorf("invalid stored household life event revision payload: %w", err)
		}
		env.Payload = canon
		if prev, ok := archivedLatest[id]; !ok || rev > prev.rev {
			archivedLatest[id] = latestRecord{rev: rev, env: env}
		}
	}

	out := make([]VersionedEnvelope[HouseholdLifeEvent], 0, len(active)+len(archivedLatest))
	out = append(out, active...)
	for id, rec := range archivedLatest {
		if rec.env.Status != EnvelopeStatusTombstoned {
			return nil, fmt.Errorf("stored household life event %q latest revision %d has status %q without active current row", id, rec.rev, rec.env.Status)
		}
		out = append(out, rec.env)
	}
	slices.SortFunc(out, func(a, b VersionedEnvelope[HouseholdLifeEvent]) int {
		return strings.Compare(a.Payload.ID, b.Payload.ID)
	})
	return out, nil
}

func readLifeEventAsOfTx(tx household.Reader, id, asOf string) (*VersionedEnvelope[HouseholdLifeEvent], bool, error) {
	if tx == nil {
		return nil, false, contractjson.Invalid(errors.New("household reader is required"))
	}
	if err := ValidateHouseholdLifeEventID(id); err != nil {
		return nil, false, contractjson.At("id", err)
	}
	if err := validateOtherAssetEffectiveAt(asOf); err != nil {
		return nil, false, contractjson.At("asOf", err)
	}
	storedEnv, err := storage.ReadAsOf[HouseholdLifeEvent](
		tx,
		householdLifeEventRevisionCollection,
		[]string{id},
		storage.AsOfQuery{EffectiveDate: asOf},
		HouseholdLifeEventSchemaVersion,
		nil,
	)
	if err != nil {
		if errors.Is(err, household.ErrNotFound) {
			return nil, false, nil
		}
		return nil, false, err
	}
	env := fromStorageEnvelope(storedEnv)
	if env.Payload.ID != id {
		return nil, false, fmt.Errorf("stored household life event payload id %q does not match key %q", env.Payload.ID, id)
	}
	canon, err := env.Payload.Canonical()
	if err != nil {
		return nil, false, fmt.Errorf("invalid stored household life event payload: %w", err)
	}
	env.Payload = canon
	return &env, true, nil
}

func listLifeEventsAsOfTx(tx household.Reader, asOf string, includeArchived bool) ([]VersionedEnvelope[HouseholdLifeEvent], error) {
	if tx == nil {
		return nil, contractjson.Invalid(errors.New("household reader is required"))
	}
	if err := validateOtherAssetEffectiveAt(asOf); err != nil {
		return nil, contractjson.At("asOf", err)
	}
	records, err := storage.ScanAsOf[HouseholdLifeEvent](
		tx,
		householdLifeEventRevisionCollection,
		nil,
		storage.AsOfQuery{
			EffectiveDate:     asOf,
			IncludeTombstoned: includeArchived,
		},
		HouseholdLifeEventSchemaVersion,
		nil,
	)
	if err != nil {
		return nil, err
	}
	out := make([]VersionedEnvelope[HouseholdLifeEvent], 0, len(records))
	for _, rec := range records {
		env := fromStorageEnvelope(rec.Envelope)
		if len(rec.EntityParts) != 1 || env.Payload.ID != rec.EntityParts[0] {
			return nil, fmt.Errorf("stored household life event payload id %q does not match key %v", env.Payload.ID, rec.EntityParts)
		}
		canon, err := env.Payload.Canonical()
		if err != nil {
			return nil, fmt.Errorf("invalid stored household life event payload: %w", err)
		}
		env.Payload = canon
		out = append(out, env)
	}
	slices.SortFunc(out, func(a, b VersionedEnvelope[HouseholdLifeEvent]) int {
		return strings.Compare(a.Payload.ID, b.Payload.ID)
	})
	return out, nil
}

func lifeEventMatchesFilter(ev HouseholdLifeEvent, req ListLifeEventsRequest) bool {
	if req.Kind != "" && ev.Kind != req.Kind {
		return false
	}
	if req.Status != "" && ev.Status != req.Status {
		return false
	}
	if req.EntityID != "" && !slices.Contains(ev.AffectedEntityIDs, req.EntityID) {
		return false
	}
	if req.GoalID != "" && !slices.Contains(ev.AffectedGoalIDs, req.GoalID) {
		return false
	}
	return true
}

// getLifeEventTx reads one HouseholdLifeEvent envelope inside an existing read
// or write transaction. When req.AsOf is omitted it reads the active row from
// v1/householdlifeevent; when req.AsOf is supplied (YYYY-MM-DD) it resolves
// bi-temporally from v1/householdlifeeventrev via storage.ReadAsOf.
func getLifeEventTx(tx household.Reader, req GetLifeEventRequest) (VersionedEnvelope[HouseholdLifeEvent], error) {
	var zero VersionedEnvelope[HouseholdLifeEvent]
	if tx == nil {
		return zero, contractjson.Invalid(errors.New("household reader is required"))
	}
	if err := req.Validate(); err != nil {
		return zero, err
	}
	if req.AsOf == "" {
		_, env, err := readActiveLifeEvent(tx, req.ID)
		return env, err
	}
	env, ok, err := readLifeEventAsOfTx(tx, req.ID, req.AsOf)
	if err != nil {
		return zero, err
	}
	if !ok {
		return zero, errNotFound(fmt.Sprintf("household life event %q not found as of %s", req.ID, req.AsOf))
	}
	return *env, nil
}

// listLifeEventsTx returns HouseholdLifeEvent envelopes inside an existing read
// or write transaction, sorted ascending by ID and filtered conjunctively by
// asOf, kind, status, entityId, goalId, and includeArchived.
func listLifeEventsTx(tx household.Reader, req ListLifeEventsRequest) ([]VersionedEnvelope[HouseholdLifeEvent], error) {
	if tx == nil {
		return nil, contractjson.Invalid(errors.New("household reader is required"))
	}
	if err := req.Validate(); err != nil {
		return nil, err
	}
	var (
		all []VersionedEnvelope[HouseholdLifeEvent]
		err error
	)
	switch {
	case req.AsOf != "":
		all, err = listLifeEventsAsOfTx(tx, req.AsOf, req.IncludeArchived)
	case req.IncludeArchived:
		all, err = listAllLifeEventsTx(tx)
	default:
		all, err = readActiveLifeEventsTx(tx)
	}
	if err != nil {
		return nil, err
	}
	out := make([]VersionedEnvelope[HouseholdLifeEvent], 0, len(all))
	for _, env := range all {
		if lifeEventMatchesFilter(env.Payload, req) {
			out = append(out, env)
		}
	}
	return out, nil
}

// saveLifeEventTx creates, replaces, or monotonically re-adopts a
// HouseholdLifeEvent inside an existing write transaction using C0 WriteDual on
// v1/householdlifeevent and v1/householdlifeeventrev.
func saveLifeEventTx(tx household.Writer, now time.Time, req SaveLifeEventRequest) (VersionedEnvelope[HouseholdLifeEvent], error) {
	var zero VersionedEnvelope[HouseholdLifeEvent]
	if tx == nil {
		return zero, contractjson.Invalid(errors.New("household writer is required"))
	}
	canonReq, err := req.Canonical()
	if err != nil {
		return zero, err
	}
	newPayloadRaw, err := json.Marshal(canonReq.Payload)
	if err != nil {
		return zero, err
	}

	id := canonReq.Payload.ID
	var (
		nextRev int64
		curEnv  VersionedEnvelope[HouseholdLifeEvent]
		isNoOp  bool
	)
	curRev, activeEnv, err := readActiveLifeEvent(tx, id)
	switch {
	case err == nil:
		if canonReq.ExpectedRevision.IsEmpty() {
			return zero, errAlreadyExists(fmt.Sprintf("household life event %q already exists", id))
		}
		nextRev, err = checkRequiredCounterRevision("expectedRevision", canonReq.ExpectedRevision, curRev)
		if err != nil {
			if errors.Is(err, ErrRevisionConflict) {
				return zero, errRevisionConflict(fmt.Sprintf("household life event %q is at revision %s", id, RevisionFromInt64(curRev)))
			}
			return zero, err
		}
		curPayloadRaw, marshalErr := json.Marshal(activeEnv.Payload)
		if marshalErr != nil {
			return zero, marshalErr
		}
		if bytes.Equal(newPayloadRaw, curPayloadRaw) &&
			canonReq.EffectiveAt == activeEnv.EffectiveAt &&
			canonReq.ActorEntityID == activeEnv.ActorEntityID &&
			canonReq.SourceDocID == activeEnv.SourceDocID &&
			canonReq.ProposalID == activeEnv.ProposalID {
			curEnv = activeEnv
			isNoOp = true
		}
	case errors.Is(err, ErrNotFound):
		latestRev, histErr := storage.LatestRevision(tx, householdLifeEventRevisionCollection, []string{id})
		if histErr != nil {
			return zero, histErr
		}
		if latestRev == 0 {
			if !canonReq.ExpectedRevision.IsEmpty() {
				return zero, errNotFound(fmt.Sprintf("household life event %q not found", id))
			}
			nextRev = 1
		} else {
			latestKey := household.Key{
				Collection: householdLifeEventRevisionCollection,
				Parts:      []string{id, storage.FormatRevisionKey(latestRev)},
			}
			rawLatest, getErr := tx.Get(latestKey)
			if getErr != nil {
				return zero, getErr
			}
			_, latestEnv, decErr := decodeHouseholdLifeEventStoredEnvelope(rawLatest)
			if decErr != nil {
				return zero, decErr
			}
			if latestEnv.Status != EnvelopeStatusTombstoned {
				return zero, fmt.Errorf("stored household life event %q latest revision %d has status %q without active current row", id, latestRev, latestEnv.Status)
			}
			if canonReq.ExpectedRevision.IsEmpty() {
				if latestRev == math.MaxInt64 {
					return zero, contractjson.At("expectedRevision", errors.New("revision exceeds maximum counter value"))
				}
				nextRev = latestRev + 1
			} else {
				nextRev, err = checkRequiredCounterRevision("expectedRevision", canonReq.ExpectedRevision, latestRev)
				if err != nil {
					if errors.Is(err, ErrRevisionConflict) {
						return zero, errRevisionConflict(fmt.Sprintf("archived household life event %q is at revision %s", id, RevisionFromInt64(latestRev)))
					}
					return zero, err
				}
			}
		}
	default:
		return zero, err
	}

	if isNoOp {
		return curEnv, nil
	}

	now = normalizeTxNow(now)
	env := VersionedEnvelope[HouseholdLifeEvent]{
		SchemaVersion: HouseholdLifeEventSchemaVersion,
		Revision:      RevisionFromInt64(nextRev),
		Status:        EnvelopeStatusActive,
		EffectiveAt:   canonReq.EffectiveAt,
		RecordedAt:    now.Format(time.RFC3339Nano),
		ActorEntityID: canonReq.ActorEntityID,
		SourceDocID:   canonReq.SourceDocID,
		ProposalID:    canonReq.ProposalID,
		Payload:       canonReq.Payload,
	}
	currentBytes, payloadRaw, err := encodeHouseholdLifeEventCurrentRecord(env, nextRev)
	if err != nil {
		return zero, err
	}
	if err := storage.WriteDual(tx, storage.DualWriteRequest{
		CurrentCollection:  householdLifeEventCurrentCollection,
		RevisionCollection: householdLifeEventRevisionCollection,
		EntityParts:        []string{id},
		CurrentValue:       currentBytes,
		SchemaVersion:      HouseholdLifeEventSchemaVersion,
		Revision:           nextRev,
		EffectiveAt:        canonReq.EffectiveAt,
		RecordedAt:         now,
		ActorEntityID:      canonReq.ActorEntityID,
		SourceDocID:        canonReq.SourceDocID,
		ProposalID:         canonReq.ProposalID,
		Payload:            payloadRaw,
	}); err != nil {
		return zero, err
	}
	return env, nil
}

// archiveLifeEventTx tombstones an active HouseholdLifeEvent inside an existing
// write transaction at req.ExpectedRevision == N using C0 TombstoneDual on
// v1/householdlifeevent and v1/householdlifeeventrev.
func archiveLifeEventTx(tx household.Writer, now time.Time, req ArchiveLifeEventRequest) (VersionedEnvelope[HouseholdLifeEvent], error) {
	var zero VersionedEnvelope[HouseholdLifeEvent]
	if tx == nil {
		return zero, contractjson.Invalid(errors.New("household writer is required"))
	}
	if err := req.Validate(); err != nil {
		return zero, err
	}

	curRev, curEnv, err := readActiveLifeEvent(tx, req.ID)
	if err != nil {
		return zero, err
	}
	nextRev, err := checkRequiredCounterRevision("expectedRevision", req.ExpectedRevision, curRev)
	if err != nil {
		if errors.Is(err, ErrRevisionConflict) {
			return zero, errRevisionConflict(fmt.Sprintf("household life event %q is at revision %s", req.ID, RevisionFromInt64(curRev)))
		}
		return zero, err
	}

	payloadRaw, err := json.Marshal(curEnv.Payload)
	if err != nil {
		return zero, err
	}
	now = normalizeTxNow(now)
	if err := storage.TombstoneDual(tx, storage.DualWriteRequest{
		CurrentCollection:  householdLifeEventCurrentCollection,
		RevisionCollection: householdLifeEventRevisionCollection,
		EntityParts:        []string{req.ID},
		SchemaVersion:      HouseholdLifeEventSchemaVersion,
		Revision:           nextRev,
		EffectiveAt:        req.EffectiveAt,
		RecordedAt:         now,
		ActorEntityID:      req.ActorEntityID,
		SourceDocID:        req.SourceDocID,
		ProposalID:         req.ProposalID,
		Payload:            json.RawMessage(payloadRaw),
	}); err != nil {
		return zero, err
	}
	return VersionedEnvelope[HouseholdLifeEvent]{
		SchemaVersion: HouseholdLifeEventSchemaVersion,
		Revision:      RevisionFromInt64(nextRev),
		Status:        EnvelopeStatusTombstoned,
		EffectiveAt:   req.EffectiveAt,
		RecordedAt:    now.Format(time.RFC3339Nano),
		ActorEntityID: req.ActorEntityID,
		SourceDocID:   req.SourceDocID,
		ProposalID:    req.ProposalID,
		Payload:       curEnv.Payload,
	}, nil
}

type monthlyImpactBucket struct {
	incomeCents      int64
	expenseCents     int64
	debtPaymentCents int64
	oneTimeCashCents int64
	oneTimeTaxCents  int64
	eventIDs         map[string]struct{}
}

func formatYearMonthOffset(baseYear int, baseMonth time.Month, offset int) string {
	totalMonths := baseYear*12 + int(baseMonth-1) + offset
	year := totalMonths / 12
	month := totalMonths%12 + 1
	return fmt.Sprintf("%04d-%02d", year, month)
}

func calendarMonthOffset(asOf, target time.Time) int {
	return (target.Year()-asOf.Year())*12 + int(target.Month()-asOf.Month())
}

func knownBalanceCents(b *Balance) (cents int64, present bool, known bool) {
	if b == nil {
		return 0, false, false
	}
	v, ok := b.Value()
	if !ok {
		return 0, true, false
	}
	return v.Cents(), true, true
}

func isInvestMappableLifeEventKind(k HouseholdLifeEventKind) bool {
	switch k {
	case LifeEventKindEmploymentChange,
		LifeEventKindParentalLeave,
		LifeEventKindBirthAdoption,
		LifeEventKindMemberDeath,
		LifeEventKindDisabilityLTCShock:
		return true
	default:
		return false
	}
}

func mapLifeEventToInvest(ev HouseholdLifeEvent, startOffset int, endOffset int) (LifeEvent, error) {
	id := ev.ID
	name := ev.Name
	mapped := LifeEvent{
		ID:          &id,
		Name:        &name,
		EarnerIndex: float64(*ev.InvestMapping.EarnerIndex),
		Year:        float64(startOffset) / 12,
	}
	switch ev.Kind {
	case LifeEventKindEmploymentChange:
		if ev.InvestMapping.NewAnnualSalary != nil && ev.InvestMapping.NewAnnualSalary.Cents() > 0 {
			mapped.Type = LifeEventsTypeKindSalaryChange
			mapped.Parameters = &LifeEventParameters{
				NewSalary: cloneOtherAssetUSD(ev.InvestMapping.NewAnnualSalary),
			}
		} else {
			mapped.Type = LifeEventsTypeKindQuitJob
		}
	case LifeEventKindParentalLeave:
		mapped.Type = LifeEventsTypeKindCareerBreak
		if ev.EndDate != "" {
			durationMonths := endOffset - startOffset + 1
			if durationMonths < 1 {
				durationMonths = 1
			}
			durYears := float64(durationMonths) / 12
			mapped.Parameters = &LifeEventParameters{
				Duration: &durYears,
			}
		}
	case LifeEventKindBirthAdoption:
		mapped.Type = LifeEventsTypeKindHaveChildren
		if cents, _, known := knownBalanceCents(ev.Impacts.MonthlyExpenseDelta); known && cents != 0 {
			annualCents, err := checkedMul64(cents, 12)
			if err != nil {
				return LifeEvent{}, fmt.Errorf("life event %q annual spending change overflow: %w", ev.ID, err)
			}
			annualUSD := USDFromCents(annualCents)
			mapped.Parameters = &LifeEventParameters{
				SpendingChange: &annualUSD,
			}
		}
	case LifeEventKindMemberDeath:
		mapped.Type = LifeEventsTypeKindEarnerDeath
		params := &LifeEventParameters{}
		hasParam := false
		if ev.InvestMapping.LifeInsuranceLumpSum != nil {
			params.LifeInsuranceLumpSum = cloneOtherAssetUSD(ev.InvestMapping.LifeInsuranceLumpSum)
			hasParam = true
		}
		if ev.InvestMapping.SSSurvivorAnnualBenefit != nil {
			params.SSSurvivorAnnualBenefit = cloneOtherAssetUSD(ev.InvestMapping.SSSurvivorAnnualBenefit)
			hasParam = true
		}
		if ev.InvestMapping.SurvivorSpendingFactorBps != nil {
			factor := float64(*ev.InvestMapping.SurvivorSpendingFactorBps) / 10000
			params.SurvivorSpendingFactor = &factor
			hasParam = true
		}
		if hasParam {
			mapped.Parameters = params
		}
	case LifeEventKindDisabilityLTCShock:
		mapped.Type = LifeEventsTypeKindEarnerDisability
		params := &LifeEventParameters{}
		hasParam := false
		if ev.InvestMapping.LTDAnnualBenefit != nil {
			params.LTDAnnualBenefit = cloneOtherAssetUSD(ev.InvestMapping.LTDAnnualBenefit)
			hasParam = true
		}
		if ev.InvestMapping.LTDIsTaxable != nil {
			params.LTDIsTaxable = cloneLifeEventBool(ev.InvestMapping.LTDIsTaxable)
			hasParam = true
		}
		if hasParam {
			mapped.Parameters = params
		}
	default:
		return LifeEvent{}, fmt.Errorf("life event %q kind %q is not Invest-mappable", ev.ID, ev.Kind)
	}
	return mapped, nil
}

// composeLifeEventsTx deterministically computes exact-cent monthly cash/capacity
// impacts, mapped planning.LifeEvent entries, optional non-mutating scenario
// composition, unmapped event diagnostics, and explicit missingInputs tokens
// within a single read-only household snapshot.
func composeLifeEventsTx(tx household.Reader, req ComposeLifeEventsRequest) (ComposeLifeEventsResult, error) {
	var zero ComposeLifeEventsResult
	if tx == nil {
		return zero, contractjson.Invalid(errors.New("household reader is required"))
	}
	canon, err := req.Canonical()
	if err != nil {
		return zero, err
	}
	asOfDate, err := parseStrictISODate(canon.AsOf)
	if err != nil {
		return zero, contractjson.At("asOf", err)
	}

	// 1. Select candidate life events bi-temporally as of canon.AsOf.
	statusAllowed := make(map[HouseholdLifeEventStatus]bool, 4)
	if len(canon.IncludeStatuses) > 0 {
		for _, s := range canon.IncludeStatuses {
			statusAllowed[s] = true
		}
	} else if len(canon.EventIDs) > 0 {
		// Explicit EventIDs include planned, hypothetical, and occurred events
		// by default while excluding canceled unless explicitly requested.
		statusAllowed[LifeEventStatusPlanned] = true
		statusAllowed[LifeEventStatusHypothetical] = true
		statusAllowed[LifeEventStatusOccurred] = true
	} else {
		// Unfiltered composition defaults to planned and occurred events.
		statusAllowed[LifeEventStatusPlanned] = true
		statusAllowed[LifeEventStatusOccurred] = true
	}

	selected := make([]HouseholdLifeEvent, 0)
	if len(canon.EventIDs) > 0 {
		for _, id := range canon.EventIDs {
			env, ok, err := readLifeEventAsOfTx(tx, id, canon.AsOf)
			if err != nil {
				return zero, err
			}
			if !ok {
				return zero, errNotFound(fmt.Sprintf("household life event %q not found as of %s", id, canon.AsOf))
			}
			if statusAllowed[env.Payload.Status] {
				selected = append(selected, env.Payload)
			}
		}
	} else {
		all, err := listLifeEventsAsOfTx(tx, canon.AsOf, false)
		if err != nil {
			return zero, err
		}
		for _, env := range all {
			if statusAllowed[env.Payload.Status] {
				selected = append(selected, env.Payload)
			}
		}
	}
	slices.SortFunc(selected, func(a, b HouseholdLifeEvent) int {
		return strings.Compare(a.ID, b.ID)
	})

	appliedEventIDs := make([]string, 0, len(selected))
	missingSet := make(map[string]struct{})
	entityExists := make(map[string]bool)
	buckets := make(map[int]*monthlyImpactBucket)
	investEvents := make([]LifeEvent, 0)
	unmapped := make([]UnmappedLifeEventDiagnostic, 0)

	getBucket := func(offset int) *monthlyImpactBucket {
		b, ok := buckets[offset]
		if !ok {
			b = &monthlyImpactBucket{eventIDs: make(map[string]struct{})}
			buckets[offset] = b
		}
		return b
	}

	for _, ev := range selected {
		appliedEventIDs = append(appliedEventIDs, ev.ID)

		// Verify referenced C1 entities as of canon.AsOf without fabricating missing links.
		for _, entityID := range ev.AffectedEntityIDs {
			exists, checked := entityExists[entityID]
			if !checked {
				_, entErr := storage.ReadAsOf[HouseholdEntity](
					tx,
					householdEntityRevisionCollection,
					[]string{entityID},
					storage.AsOfQuery{EffectiveDate: canon.AsOf},
					ownershipSchemaVersion,
					nil,
				)
				if entErr != nil {
					if errors.Is(entErr, household.ErrNotFound) {
						exists = false
					} else {
						return zero, entErr
					}
				} else {
					exists = true
				}
				entityExists[entityID] = exists
			}
			if !exists {
				missingSet["dangling_entity:"+entityID] = struct{}{}
			}
		}

		evDate, err := parseStrictISODate(ev.EventDate)
		if err != nil {
			return zero, fmt.Errorf("stored life event %q invalid eventDate: %w", ev.ID, err)
		}
		startOffset := calendarMonthOffset(asOfDate, evDate)
		endOffset := canon.HorizonMonths
		if ev.EndDate != "" {
			endDate, err := parseStrictISODate(ev.EndDate)
			if err != nil {
				return zero, fmt.Errorf("stored life event %q invalid endDate: %w", ev.ID, err)
			}
			endOffset = calendarMonthOffset(asOfDate, endDate)
		}

		incomeCents, incomePresent, incomeKnown := knownBalanceCents(ev.Impacts.MonthlyIncomeDelta)
		expenseCents, expensePresent, expenseKnown := knownBalanceCents(ev.Impacts.MonthlyExpenseDelta)
		debtCents, debtPresent, debtKnown := knownBalanceCents(ev.Impacts.LiabilityMonthlyPaymentDelta)
		oneTimeCashCents, oneTimeCashPresent, oneTimeCashKnown := knownBalanceCents(ev.Impacts.OneTimeCashFlow)
		oneTimeTaxCents, oneTimeTaxPresent, oneTimeTaxKnown := knownBalanceCents(ev.Impacts.OneTimeTaxImpact)

		hasRecurringSpec := incomePresent || expensePresent || debtPresent
		oneTimeInHorizon := ev.EventDate >= canon.AsOf && startOffset >= 0 && startOffset <= canon.HorizonMonths

		recStart := startOffset
		if ev.EventDate < canon.AsOf {
			recStart = 1
		}
		recEnd := min(endOffset, canon.HorizonMonths)
		recurringWindowValid := (ev.EndDate == "" || ev.EndDate >= canon.AsOf) && recStart <= recEnd
		inHorizon := oneTimeInHorizon || (recurringWindowValid && hasRecurringSpec)

		if !inHorizon {
			unmapped = append(unmapped, UnmappedLifeEventDiagnostic{
				EventID: ev.ID,
				Kind:    ev.Kind,
				Reason:  LifeEventUnmappedOutsideHorizon,
				Message: fmt.Sprintf("life event %q (%s) falls outside composition horizon [%s, +%d months]", ev.ID, ev.Kind, canon.AsOf, canon.HorizonMonths),
			})
			continue
		}

		// Non-fabrication missing-input checks for active in-horizon events.
		if ev.Impacts.TaxTreatment.RequiresExplicitTaxImpact() && (!oneTimeTaxPresent || !oneTimeTaxKnown) {
			missingSet["life_event_tax_impact:"+ev.ID] = struct{}{}
		}
		if incomePresent && !incomeKnown {
			missingSet["life_event_monthly_income_delta:"+ev.ID] = struct{}{}
		}
		if expensePresent && !expenseKnown {
			missingSet["life_event_monthly_expense_delta:"+ev.ID] = struct{}{}
		}
		if debtPresent && !debtKnown {
			missingSet["life_event_liability_monthly_payment_delta:"+ev.ID] = struct{}{}
		}
		if oneTimeCashPresent && !oneTimeCashKnown {
			missingSet["life_event_one_time_cash_flow:"+ev.ID] = struct{}{}
		}

		// Aggregate exact-cent recurring monthly deltas.
		if recurringWindowValid && ((incomeKnown && incomeCents != 0) || (expenseKnown && expenseCents != 0) || (debtKnown && debtCents != 0)) {
			for m := recStart; m <= recEnd; m++ {
				b := getBucket(m)
				if incomeKnown && incomeCents != 0 {
					b.incomeCents, err = checkedAdd64(b.incomeCents, incomeCents)
					if err != nil {
						return zero, fmt.Errorf("month %d incomeDelta overflow: %w", m, err)
					}
				}
				if expenseKnown && expenseCents != 0 {
					b.expenseCents, err = checkedAdd64(b.expenseCents, expenseCents)
					if err != nil {
						return zero, fmt.Errorf("month %d expenseDelta overflow: %w", m, err)
					}
				}
				if debtKnown && debtCents != 0 {
					b.debtPaymentCents, err = checkedAdd64(b.debtPaymentCents, debtCents)
					if err != nil {
						return zero, fmt.Errorf("month %d debtPaymentDelta overflow: %w", m, err)
					}
				}
				b.eventIDs[ev.ID] = struct{}{}
			}
		}

		// Aggregate exact-cent one-time cash and tax impacts on eventDate's month.
		if oneTimeInHorizon && ((oneTimeCashKnown && oneTimeCashCents != 0) || (oneTimeTaxKnown && oneTimeTaxCents != 0)) {
			b := getBucket(startOffset)
			if oneTimeCashKnown && oneTimeCashCents != 0 {
				b.oneTimeCashCents, err = checkedAdd64(b.oneTimeCashCents, oneTimeCashCents)
				if err != nil {
					return zero, fmt.Errorf("month %d oneTimeCashFlow overflow: %w", startOffset, err)
				}
			}
			if oneTimeTaxKnown && oneTimeTaxCents != 0 {
				b.oneTimeTaxCents, err = checkedAdd64(b.oneTimeTaxCents, oneTimeTaxCents)
				if err != nil {
					return zero, fmt.Errorf("month %d oneTimeTaxImpact overflow: %w", startOffset, err)
				}
			}
			b.eventIDs[ev.ID] = struct{}{}
		}

		// Map eligible events into planning.LifeEvent or emit explicit diagnostic.
		if !isInvestMappableLifeEventKind(ev.Kind) {
			unmapped = append(unmapped, UnmappedLifeEventDiagnostic{
				EventID: ev.ID,
				Kind:    ev.Kind,
				Reason:  LifeEventUnmappedHouseholdLayerOnly,
				Message: fmt.Sprintf("life event %q (%s) applies at the household cash/goal layer and has no Invest Plan.LifeEvents equivalent", ev.ID, ev.Kind),
			})
			continue
		}
		if ev.InvestMapping == nil || ev.InvestMapping.EarnerIndex == nil {
			unmapped = append(unmapped, UnmappedLifeEventDiagnostic{
				EventID: ev.ID,
				Kind:    ev.Kind,
				Reason:  LifeEventUnmappedMissingEarnerIndex,
				Message: fmt.Sprintf("life event %q (%s) has no investMapping.earnerIndex and is applied only at the household cash/goal layer", ev.ID, ev.Kind),
			})
			continue
		}
		if !oneTimeInHorizon {
			unmapped = append(unmapped, UnmappedLifeEventDiagnostic{
				EventID: ev.ID,
				Kind:    ev.Kind,
				Reason:  LifeEventUnmappedAlreadyStarted,
				Message: fmt.Sprintf("life event %q (%s) started on %s before asOf %s and cannot be mapped to a non-negative Invest Plan.LifeEvents year", ev.ID, ev.Kind, ev.EventDate, canon.AsOf),
			})
			continue
		}
		mapped, err := mapLifeEventToInvest(ev, startOffset, endOffset)
		if err != nil {
			return zero, err
		}
		investEvents = append(investEvents, mapped)
	}

	// Build sorted exact-cent monthly impacts.
	monthOffsets := make([]int, 0, len(buckets))
	for m := range buckets {
		monthOffsets = append(monthOffsets, m)
	}
	slices.Sort(monthOffsets)

	monthlyImpacts := make([]LifeEventMonthlyImpact, 0, len(monthOffsets))
	for _, m := range monthOffsets {
		b := buckets[m]
		capCents, err := checkedSub64(b.incomeCents, b.expenseCents)
		if err != nil {
			return zero, fmt.Errorf("month %d netMonthlyCapacityDelta overflow: %w", m, err)
		}
		capCents, err = checkedSub64(capCents, b.debtPaymentCents)
		if err != nil {
			return zero, fmt.Errorf("month %d netMonthlyCapacityDelta overflow: %w", m, err)
		}
		ids := make([]string, 0, len(b.eventIDs))
		for id := range b.eventIDs {
			ids = append(ids, id)
		}
		slices.Sort(ids)
		monthlyImpacts = append(monthlyImpacts, LifeEventMonthlyImpact{
			MonthOffset:             m,
			Month:                   formatYearMonthOffset(asOfDate.Year(), asOfDate.Month(), m),
			IncomeDelta:             USDFromCents(b.incomeCents),
			ExpenseDelta:            USDFromCents(b.expenseCents),
			DebtPaymentDelta:        USDFromCents(b.debtPaymentCents),
			OneTimeCashFlow:         USDFromCents(b.oneTimeCashCents),
			OneTimeTaxImpact:        USDFromCents(b.oneTimeTaxCents),
			NetMonthlyCapacityDelta: USDFromCents(capCents),
			EventIDs:                ids,
		})
	}

	slices.SortFunc(investEvents, func(a, b LifeEvent) int {
		if c := cmp.Compare(a.Year, b.Year); c != 0 {
			return c
		}
		var aID, bID string
		if a.ID != nil {
			aID = *a.ID
		}
		if b.ID != nil {
			bID = *b.ID
		}
		return strings.Compare(aID, bID)
	})

	slices.SortFunc(unmapped, func(a, b UnmappedLifeEventDiagnostic) int {
		if c := strings.Compare(a.EventID, b.EventID); c != 0 {
			return c
		}
		return strings.Compare(a.Reason, b.Reason)
	})

	missingInputs := make([]string, 0, len(missingSet))
	for token := range missingSet {
		missingInputs = append(missingInputs, token)
	}
	slices.Sort(missingInputs)

	completeness := "complete"
	if len(missingInputs) > 0 {
		completeness = "partial"
	}

	res := ComposeLifeEventsResult{
		AsOf:                     canon.AsOf,
		HorizonMonths:            canon.HorizonMonths,
		Completeness:             completeness,
		AppliedEventIDs:          appliedEventIDs,
		MonthlyImpacts:           monthlyImpacts,
		InvestLifeEvents:         investEvents,
		UnmappedEventDiagnostics: unmapped,
		MissingInputs:            missingInputs,
	}

	// Optional read-only scenario overlay composition (never mutates stored scenarios).
	if canon.ScenarioID != "" {
		header, err := storage.Get[storage.ScenarioHeader](tx, storage.K("scenario", canon.ScenarioID))
		if err != nil {
			return zero, err
		}
		storedScenario, err := storage.ReadWithHeader(tx, canon.ScenarioID, header)
		if err != nil {
			return zero, err
		}
		plan, err := decodeStoredPlan(storedScenario.Input)
		if err != nil {
			return zero, err
		}
		composedPlan := plan
		merged := make([]LifeEvent, 0, len(plan.LifeEvents)+len(investEvents))
		merged = append(merged, plan.LifeEvents...)
		merged = append(merged, investEvents...)
		composedPlan.LifeEvents = merged

		res.ScenarioID = canon.ScenarioID
		res.ScenarioRevision = RevisionFromInt64(header.Revision)
		res.ComposedPlan = &composedPlan
	}

	return res, nil
}

// SaveLifeEvent creates, replaces, or monotonically re-adopts a
// HouseholdLifeEvent in one atomic transaction over v1/householdlifeevent and
// append-only v1/householdlifeeventrev using C0 WriteDual.
//
// Pre-write canonicalization, domain validation (all 11 kinds, 4 statuses,
// non-inference taxTreatment enum, endDate >= eventDate, and offline
// secret/BIP-39 scanning) run before opening a write transaction so invalid
// requests leave zero partial rows.
func (h *Household) SaveLifeEvent(ctx context.Context, req SaveLifeEventRequest) (VersionedEnvelope[HouseholdLifeEvent], error) {
	if _, err := req.Canonical(); err != nil {
		return VersionedEnvelope[HouseholdLifeEvent]{}, err
	}
	return transaction(ctx, h.db.Update, func(tx household.Writer) (VersionedEnvelope[HouseholdLifeEvent], error) {
		return saveLifeEventTx(tx, time.Now().UTC(), req)
	})
}

// GetLifeEvent returns the HouseholdLifeEvent identified by req.ID. When
// req.AsOf is empty it reads the current active row from v1/householdlifeevent;
// when req.AsOf is supplied (YYYY-MM-DD) it resolves bi-temporally from
// v1/householdlifeeventrev via storage.ReadAsOf. Returns ErrNotFound when
// absent or tombstoned, and fails closed with ErrUnsupportedSchemaVersion when
// a stored envelope has schemaVersion > HouseholdLifeEventSchemaVersion.
func (h *Household) GetLifeEvent(ctx context.Context, req GetLifeEventRequest) (VersionedEnvelope[HouseholdLifeEvent], error) {
	if err := req.Validate(); err != nil {
		return VersionedEnvelope[HouseholdLifeEvent]{}, err
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) (VersionedEnvelope[HouseholdLifeEvent], error) {
		return getLifeEventTx(tx, req)
	})
}

// ListLifeEvents returns HouseholdLifeEvent envelopes sorted ascending by ID,
// optionally filtered conjunctively by bi-temporal asOf, kind, status,
// entityId, goalId, and includeArchived. Returns an empty non-nil slice on zero
// matches.
func (h *Household) ListLifeEvents(ctx context.Context, req ListLifeEventsRequest) ([]VersionedEnvelope[HouseholdLifeEvent], error) {
	if err := req.Validate(); err != nil {
		return nil, err
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) ([]VersionedEnvelope[HouseholdLifeEvent], error) {
		return listLifeEventsTx(tx, req)
	})
}

// ArchiveLifeEvent tombstones the active HouseholdLifeEvent identified by
// req.ID at req.ExpectedRevision == N in one atomic transaction via
// storage.TombstoneDual, appending tombstoned revision N+1 to
// v1/householdlifeeventrev and deleting the active row from
// v1/householdlifeevent while preserving immutable revision history for
// bi-temporal AsOf replay and monotonic re-adoption.
func (h *Household) ArchiveLifeEvent(ctx context.Context, req ArchiveLifeEventRequest) (VersionedEnvelope[HouseholdLifeEvent], error) {
	if err := req.Validate(); err != nil {
		return VersionedEnvelope[HouseholdLifeEvent]{}, err
	}
	return transaction(ctx, h.db.Update, func(tx household.Writer) (VersionedEnvelope[HouseholdLifeEvent], error) {
		return archiveLifeEventTx(tx, time.Now().UTC(), req)
	})
}

// ComposeLifeEvents deterministically evaluates selected HouseholdLifeEvent
// records inside a single read-only household snapshot, returning exact-cent
// monthly cash/capacity impacts, mapped planning.LifeEvent entries, optional
// non-mutating scenario composition, explicit unmappedEventDiagnostics, and
// missingInputs tokens without fabricating tax or legal outcomes.
func (h *Household) ComposeLifeEvents(ctx context.Context, req ComposeLifeEventsRequest) (ComposeLifeEventsResult, error) {
	if err := req.Validate(); err != nil {
		return ComposeLifeEventsResult{}, err
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) (ComposeLifeEventsResult, error) {
		return composeLifeEventsTx(tx, req)
	})
}
