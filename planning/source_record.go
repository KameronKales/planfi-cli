package planning

import (
	"cmp"
	"crypto/sha256"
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

func decodeSourceRecordStoredEnvelope(rawRow []byte) (int64, VersionedEnvelope[SourceRecord], error) {
	var zero VersionedEnvelope[SourceRecord]
	var stored storage.RevisionRecord
	if err := json.Unmarshal(rawRow, &stored); err != nil {
		return 0, zero, fmt.Errorf("decode stored source record: %w", err)
	}
	if stored.Revision <= 0 {
		return 0, zero, errors.New("invalid stored source record revision")
	}
	env, err := DecodeVersioned[SourceRecord]([]byte(stored.Envelope), SourceRecordSchemaVersion, nil)
	if err != nil {
		return 0, zero, err
	}
	if env.Revision != RevisionFromInt64(stored.Revision) {
		return 0, zero, fmt.Errorf("stored source record revision %d does not match envelope revision %q", stored.Revision, env.Revision)
	}
	return stored.Revision, env, nil
}

func encodeSourceRecordCurrentRecord(env VersionedEnvelope[SourceRecord], rev int64) ([]byte, json.RawMessage, error) {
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

// loadSourceRecordTx loads the current active SourceRecord envelope for canonical
// composite id from v1/sourcerecord. Returns (0, zero, false, nil) when absent or
// tombstoned.
func loadSourceRecordTx(tx household.Reader, id string) (int64, VersionedEnvelope[SourceRecord], bool, error) {
	var zero VersionedEnvelope[SourceRecord]
	if tx == nil {
		return 0, zero, false, contractjson.Invalid(errors.New("household reader is required"))
	}
	raw, err := tx.Get(household.Key{Collection: sourceRecordCollection, Parts: []string{id}})
	if err != nil {
		if errors.Is(err, household.ErrNotFound) {
			return 0, zero, false, nil
		}
		return 0, zero, false, err
	}
	rev, env, err := decodeSourceRecordStoredEnvelope(raw)
	if err != nil {
		return 0, zero, false, err
	}
	if env.Status != EnvelopeStatusActive {
		return 0, zero, false, nil
	}
	if env.Payload.ID != id {
		return 0, zero, false, fmt.Errorf("stored source record payload id %q does not match key %q", env.Payload.ID, id)
	}
	canon, err := env.Payload.Canonical()
	if err != nil {
		return 0, zero, false, fmt.Errorf("invalid stored source record payload: %w", err)
	}
	env.Payload = canon
	return rev, env, true, nil
}

// loadSourceRecordByPartsTx formats the canonical SourceRecord composite key and
// loads the current active envelope if present.
func loadSourceRecordByPartsTx(tx household.Reader, sourceID string, domain DataSourceDomain, externalRecordID string) (int64, VersionedEnvelope[SourceRecord], bool, error) {
	id, err := FormatSourceRecordID(sourceID, domain, externalRecordID)
	if err != nil {
		return 0, VersionedEnvelope[SourceRecord]{}, false, err
	}
	return loadSourceRecordTx(tx, id)
}

// listActiveSourceRecordsTx reads all active SourceRecord envelopes from
// v1/sourcerecord sorted ascending by canonical ID.
func listActiveSourceRecordsTx(tx household.Reader) ([]VersionedEnvelope[SourceRecord], error) {
	if tx == nil {
		return nil, contractjson.Invalid(errors.New("household reader is required"))
	}
	rows, err := tx.Scan(sourceRecordCollection, household.ScanOptions{})
	if err != nil {
		return nil, err
	}
	out := make([]VersionedEnvelope[SourceRecord], 0, len(rows))
	for _, row := range rows {
		_, env, err := decodeSourceRecordStoredEnvelope(row.Value)
		if err != nil {
			return nil, err
		}
		if env.Status != EnvelopeStatusActive {
			continue
		}
		if len(row.Parts) != 1 || env.Payload.ID != row.Parts[0] {
			return nil, fmt.Errorf("stored source record payload id %q does not match key %v", env.Payload.ID, row.Parts)
		}
		canon, err := env.Payload.Canonical()
		if err != nil {
			return nil, fmt.Errorf("invalid stored source record payload: %w", err)
		}
		env.Payload = canon
		out = append(out, env)
	}
	slices.SortFunc(out, func(a, b VersionedEnvelope[SourceRecord]) int {
		return strings.Compare(a.Payload.ID, b.Payload.ID)
	})
	return out, nil
}

// listSourceRecordsForTargetDomainTx returns all active SourceRecord envelopes
// matching (domain, targetRef), sorted ascending by canonical ID.
func listSourceRecordsForTargetDomainTx(tx household.Reader, domain DataSourceDomain, targetRef SourceTargetRef) ([]VersionedEnvelope[SourceRecord], error) {
	all, err := listActiveSourceRecordsTx(tx)
	if err != nil {
		return nil, err
	}
	var canonRef SourceTargetRef
	if !targetRef.IsEmpty() {
		canonRef, err = ParseSourceTargetRef(string(targetRef))
		if err != nil {
			return nil, contractjson.At("targetRef", err)
		}
	}
	out := make([]VersionedEnvelope[SourceRecord], 0)
	for _, env := range all {
		if env.Payload.Domain == domain && env.Payload.TargetRef == canonRef {
			out = append(out, env)
		}
	}
	return out, nil
}

// summarizePendingSourceRecordsTx counts active pending SourceRecord rows for
// (targetRef, domain) and sums their exact integer-cent amounts.
func summarizePendingSourceRecordsTx(tx household.Reader, targetRef SourceTargetRef, domain DataSourceDomain) (int, USD, error) {
	records, err := listSourceRecordsForTargetDomainTx(tx, domain, targetRef)
	if err != nil {
		return 0, USD{}, err
	}
	var count int
	var sumCents int64
	for _, env := range records {
		if env.Payload.LifecycleState != SourceRecordStatePending {
			continue
		}
		count++
		if env.Payload.Amount != nil {
			sumCents += env.Payload.Amount.Cents()
		}
	}
	return count, USDFromCents(sumCents), nil
}

type sourceRecordWriteMeta struct {
	EffectiveAt   string
	ActorEntityID string
	SourceDocID   string
	ProposalID    string
}

// writeSourceRecordTx persists rec as the next monotonic C0 VersionedEnvelope[SourceRecord]
// revision across v1/sourcerecord and append-only v1/sourcerecordrev.
func writeSourceRecordTx(tx household.Writer, now time.Time, rec SourceRecord, meta sourceRecordWriteMeta) (VersionedEnvelope[SourceRecord], error) {
	var zero VersionedEnvelope[SourceRecord]
	if tx == nil {
		return zero, contractjson.Invalid(errors.New("household writer is required"))
	}
	canon, err := rec.Canonical()
	if err != nil {
		return zero, err
	}
	var nextRev int64
	curRev, _, exists, err := loadSourceRecordTx(tx, canon.ID)
	if err != nil {
		return zero, err
	}
	if exists {
		if curRev == math.MaxInt64 {
			return zero, contractjson.Invalid(errors.New("source record revision exceeds maximum counter value"))
		}
		nextRev = curRev + 1
	} else {
		latestRev, histErr := storage.LatestRevision(tx, sourceRecordRevisionCollection, []string{canon.ID})
		if histErr != nil {
			return zero, histErr
		}
		if latestRev == math.MaxInt64 {
			return zero, contractjson.Invalid(errors.New("source record revision exceeds maximum counter value"))
		}
		nextRev = latestRev + 1
	}

	effectiveAt := meta.EffectiveAt
	if effectiveAt == "" {
		effectiveAt = canon.EffectiveDate
	}
	now = normalizeTxNow(now)
	env := VersionedEnvelope[SourceRecord]{
		SchemaVersion: SourceRecordSchemaVersion,
		Revision:      RevisionFromInt64(nextRev),
		Status:        EnvelopeStatusActive,
		EffectiveAt:   effectiveAt,
		RecordedAt:    now.Format(time.RFC3339Nano),
		ActorEntityID: meta.ActorEntityID,
		SourceDocID:   meta.SourceDocID,
		ProposalID:    meta.ProposalID,
		Payload:       canon,
	}
	currentBytes, payloadRaw, err := encodeSourceRecordCurrentRecord(env, nextRev)
	if err != nil {
		return zero, err
	}
	if err := storage.WriteDual(tx, storage.DualWriteRequest{
		CurrentCollection:  sourceRecordCollection,
		RevisionCollection: sourceRecordRevisionCollection,
		EntityParts:        []string{canon.ID},
		CurrentValue:       currentBytes,
		SchemaVersion:      SourceRecordSchemaVersion,
		Revision:           nextRev,
		EffectiveAt:        effectiveAt,
		RecordedAt:         now,
		ActorEntityID:      meta.ActorEntityID,
		SourceDocID:        meta.SourceDocID,
		ProposalID:         meta.ProposalID,
		Payload:            payloadRaw,
	}); err != nil {
		return zero, err
	}
	return env, nil
}

// canonicalPayloadDigest computes the deterministic lowercase hex SHA-256 digest
// of a canonical financial payload struct.
func canonicalPayloadDigest(v any) (string, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return fmt.Sprintf("%x", sum), nil
}

func bankTransactionPayloadDigest(t NormalizedBankTransaction) (string, error) {
	canonRef, err := ParseSourceTargetRef(string(t.TargetRef))
	if err != nil {
		return "", err
	}
	payee, err := normalizeBoundedSingleLine("payee", t.Payee, 200)
	if err != nil {
		return "", err
	}
	type canonicalBankTxDigest struct {
		ItemType                  string `json:"itemType"`
		TargetRef                 string `json:"targetRef"`
		EffectiveDate             string `json:"effectiveDate"`
		AuthorizedDate            string `json:"authorizedDate,omitempty"`
		AmountCents               int64  `json:"amountCents"`
		Payee                     string `json:"payee"`
		BankKind                  string `json:"bankKind,omitempty"`
		Memo                      string `json:"memo,omitempty"`
		ReplacesPendingExternalID string `json:"replacesPendingExternalId,omitempty"`
	}
	return canonicalPayloadDigest(canonicalBankTxDigest{
		ItemType:                  IngestItemTypeBankTransaction,
		TargetRef:                 string(canonRef),
		EffectiveDate:             t.EffectiveDate,
		AuthorizedDate:            t.AuthorizedDate,
		AmountCents:               t.Amount.Cents(),
		Payee:                     payee,
		BankKind:                  t.BankKind,
		Memo:                      t.Memo,
		ReplacesPendingExternalID: t.ReplacesPendingExternalID,
	})
}

func bankBalancePayloadDigest(b NormalizedBankBalance) (string, error) {
	canonRef, err := ParseSourceTargetRef(string(b.TargetRef))
	if err != nil {
		return "", err
	}
	type canonicalBankBalanceDigest struct {
		ItemType      string `json:"itemType"`
		TargetRef     string `json:"targetRef"`
		EffectiveDate string `json:"effectiveDate"`
		BalanceCents  int64  `json:"balanceCents"`
	}
	return canonicalPayloadDigest(canonicalBankBalanceDigest{
		ItemType:      IngestItemTypeBankBalance,
		TargetRef:     string(canonRef),
		EffectiveDate: b.EffectiveDate,
		BalanceCents:  b.Balance.Cents(),
	})
}

func cardStatementPayloadDigest(s NormalizedCardStatement) (string, error) {
	canonRef, err := ParseSourceTargetRef(string(s.TargetRef))
	if err != nil {
		return "", err
	}
	type canonicalCardStatementDigest struct {
		ItemType              string `json:"itemType"`
		TargetRef             string `json:"targetRef"`
		StatementCloseDate    string `json:"statementCloseDate"`
		PaymentDate           string `json:"paymentDate"`
		StatementBalanceCents int64  `json:"statementBalanceCents"`
	}
	return canonicalPayloadDigest(canonicalCardStatementDigest{
		ItemType:              IngestItemTypeCardStatement,
		TargetRef:             string(canonRef),
		StatementCloseDate:    s.StatementCloseDate,
		PaymentDate:           s.PaymentDate,
		StatementBalanceCents: s.StatementBalance.Cents(),
	})
}

// buildFieldProvenance constructs a deterministic C11-compatible map of RFC 6901
// JSON Pointer field paths to FieldProvenanceEntry values.
func buildFieldProvenance(
	fields []string,
	sourceID string,
	externalRecordID string,
	observedAt string,
	effectiveDate string,
	policy ValuationPolicy,
	authorityRank int,
	sourceDocID string,
) map[string]FieldProvenanceEntry {
	if len(fields) == 0 {
		return nil
	}
	entry := FieldProvenanceEntry{
		SourceID:         sourceID,
		ExternalRecordID: externalRecordID,
		ObservedAt:       observedAt,
		EffectiveDate:    effectiveDate,
		ValuationPolicy:  policy,
		AuthorityRank:    authorityRank,
		SourceDocID:      sourceDocID,
	}
	out := make(map[string]FieldProvenanceEntry, len(fields))
	for _, field := range fields {
		out[field] = entry
	}
	return out
}

func bankTransactionFieldProvenance(t NormalizedBankTransaction, auth resolvedBindingAuthority, sourceDocID string) map[string]FieldProvenanceEntry {
	fields := []string{"/amount", "/effectiveDate", "/payee"}
	if t.AuthorizedDate != "" {
		fields = append(fields, "/authorizedDate")
	}
	if t.BankKind != "" {
		fields = append(fields, "/bankKind")
	}
	if t.Memo != "" {
		fields = append(fields, "/memo")
	}
	return buildFieldProvenance(
		fields,
		auth.Source.Payload.ID,
		t.ExternalRecordID,
		t.ObservedAt,
		t.EffectiveDate,
		auth.ValuationPolicy,
		auth.AuthorityRank,
		sourceDocID,
	)
}

func bankBalanceFieldProvenance(b NormalizedBankBalance, auth resolvedBindingAuthority, sourceDocID string) map[string]FieldProvenanceEntry {
	return buildFieldProvenance(
		[]string{"/balance", "/effectiveDate"},
		auth.Source.Payload.ID,
		b.ExternalRecordID,
		b.ObservedAt,
		b.EffectiveDate,
		auth.ValuationPolicy,
		auth.AuthorityRank,
		sourceDocID,
	)
}

func cardStatementFieldProvenance(s NormalizedCardStatement, auth resolvedBindingAuthority, sourceDocID string) map[string]FieldProvenanceEntry {
	prov := buildFieldProvenance(
		[]string{"/statementBalance", "/statementCloseDate"},
		auth.Source.Payload.ID,
		s.ExternalRecordID,
		s.ObservedAt,
		s.StatementCloseDate,
		auth.ValuationPolicy,
		auth.AuthorityRank,
		sourceDocID,
	)
	prov["/paymentDate"] = FieldProvenanceEntry{
		SourceID:         auth.Source.Payload.ID,
		ExternalRecordID: s.ExternalRecordID,
		ObservedAt:       s.ObservedAt,
		EffectiveDate:    s.PaymentDate,
		ValuationPolicy:  auth.ValuationPolicy,
		AuthorityRank:    auth.AuthorityRank,
		SourceDocID:      sourceDocID,
	}
	return prov
}

type sourceDomainExternalKey struct {
	sourceID   string
	domain     DataSourceDomain
	externalID string
}

// sourceRecordOverlay tracks persisted and in-batch staged SourceRecord states
// inside one evaluation pass so dryRun (read-only View) and commit (atomic Update)
// observe identical multi-item transitions without mutating storage prematurely.
type sourceRecordOverlay struct {
	byID       map[string]SourceRecord
	byReplaces map[sourceDomainExternalKey]string
	staged     []SourceRecord
}

func newSourceRecordOverlayTx(tx household.Reader) (*sourceRecordOverlay, error) {
	all, err := listActiveSourceRecordsTx(tx)
	if err != nil {
		return nil, err
	}
	ov := &sourceRecordOverlay{
		byID:       make(map[string]SourceRecord, len(all)),
		byReplaces: make(map[sourceDomainExternalKey]string),
	}
	for _, env := range all {
		rec := env.Payload
		ov.indexRecord(rec)
	}
	return ov, nil
}

func (ov *sourceRecordOverlay) indexRecord(rec SourceRecord) {
	ov.byID[rec.ID] = rec
	if rec.ReplacesPendingExternalID != "" && (rec.LifecycleState == SourceRecordStatePosted || rec.LifecycleState == SourceRecordStateSuperseded) {
		k := sourceDomainExternalKey{
			sourceID:   rec.SourceID,
			domain:     rec.Domain,
			externalID: rec.ReplacesPendingExternalID,
		}
		ov.byReplaces[k] = rec.ID
	}
}

func (ov *sourceRecordOverlay) stage(rec SourceRecord) {
	ov.indexRecord(rec)
	ov.staged = append(ov.staged, rec)
}

func (ov *sourceRecordOverlay) get(id string) (SourceRecord, bool) {
	rec, ok := ov.byID[id]
	return rec, ok
}

func (ov *sourceRecordOverlay) getByParts(sourceID string, domain DataSourceDomain, externalRecordID string) (SourceRecord, bool) {
	id, err := FormatSourceRecordID(sourceID, domain, externalRecordID)
	if err != nil {
		return SourceRecord{}, false
	}
	return ov.get(id)
}

func (ov *sourceRecordOverlay) findPromotedByPending(sourceID string, domain DataSourceDomain, pendingExternalID string) (SourceRecord, bool) {
	k := sourceDomainExternalKey{
		sourceID:   sourceID,
		domain:     domain,
		externalID: pendingExternalID,
	}
	postedID, ok := ov.byReplaces[k]
	if !ok {
		return SourceRecord{}, false
	}
	rec, exists := ov.byID[postedID]
	return rec, exists
}

// postedRecordsForTargetDomainDate returns all active posted SourceRecord rows
// matching (domain, targetRef, effectiveDate), sorted ascending by
// (AuthorityRank, SourceID, ID).
func (ov *sourceRecordOverlay) postedRecordsForTargetDomainDate(domain DataSourceDomain, targetRef SourceTargetRef, effectiveDate string) []SourceRecord {
	out := make([]SourceRecord, 0)
	for _, rec := range ov.byID {
		if rec.Domain == domain && rec.TargetRef == targetRef && rec.LifecycleState == SourceRecordStatePosted && rec.EffectiveDate == effectiveDate {
			out = append(out, rec)
		}
	}
	slices.SortFunc(out, func(a, b SourceRecord) int {
		if c := cmp.Compare(a.AuthorityRank, b.AuthorityRank); c != 0 {
			return c
		}
		if c := strings.Compare(a.SourceID, b.SourceID); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	return out
}

// postedRecordsForCardPaymentMonth returns all active posted SourceRecord rows
// targeting card:<cardID> in statements whose canonical payment month matches
// paymentMonth (via FieldProvenance or CanonicalRecordRef/EffectiveDate).
func (ov *sourceRecordOverlay) postedCardStatementsForTarget(targetRef SourceTargetRef) []SourceRecord {
	out := make([]SourceRecord, 0)
	for _, rec := range ov.byID {
		if rec.Domain == DataSourceDomainStatements && rec.TargetRef == targetRef && rec.LifecycleState == SourceRecordStatePosted {
			out = append(out, rec)
		}
	}
	slices.SortFunc(out, func(a, b SourceRecord) int {
		if c := cmp.Compare(a.AuthorityRank, b.AuthorityRank); c != 0 {
			return c
		}
		if c := strings.Compare(a.SourceID, b.SourceID); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	return out
}

// postedValuationRecordsForTargetDate returns all active posted SourceRecord
// rows across valuation domains (balances, holdings, tax_lots) for
// (targetRef, effectiveDate), sorted ascending by (AuthorityRank, SourceID, ID).
func (ov *sourceRecordOverlay) postedValuationRecordsForTargetDate(targetRef SourceTargetRef, effectiveDate string) []SourceRecord {
	out := make([]SourceRecord, 0)
	for _, rec := range ov.byID {
		if rec.TargetRef != targetRef || rec.LifecycleState != SourceRecordStatePosted || rec.EffectiveDate != effectiveDate {
			continue
		}
		switch rec.Domain {
		case DataSourceDomainBalances, DataSourceDomainHoldings, DataSourceDomainTaxLots:
			out = append(out, rec)
		}
	}
	slices.SortFunc(out, func(a, b SourceRecord) int {
		if c := cmp.Compare(a.AuthorityRank, b.AuthorityRank); c != 0 {
			return c
		}
		if c := strings.Compare(a.SourceID, b.SourceID); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	return out
}

// postedQuotesForCanonicalRef returns all active posted SourceRecord rows in
// the global prices domain matching canonRef ("quote:<symbol>/<asOf>"), sorted
// ascending by (AuthorityRank, SourceID, ID).
func (ov *sourceRecordOverlay) postedQuotesForCanonicalRef(canonRef string) []SourceRecord {
	out := make([]SourceRecord, 0)
	for _, rec := range ov.byID {
		if rec.Domain == DataSourceDomainPrices && rec.LifecycleState == SourceRecordStatePosted && rec.CanonicalRecordRef == canonRef {
			out = append(out, rec)
		}
	}
	slices.SortFunc(out, func(a, b SourceRecord) int {
		if c := cmp.Compare(a.AuthorityRank, b.AuthorityRank); c != 0 {
			return c
		}
		if c := strings.Compare(a.SourceID, b.SourceID); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	return out
}

type pendingPostedInput struct {
	SourceID                  string
	Domain                    DataSourceDomain
	TargetRef                 SourceTargetRef
	ExternalRecordID          string
	IncomingStatus            SourceRecordLifecycleState
	ReplacesPendingExternalID string
	EffectiveDate             string
	AuthorizedDate            string
	ObservedAt                string
	ImportedAt                string
	SourceDocID               string
	ValuationPolicy           ValuationPolicy
	AuthorityRank             int
	Amount                    *USD
	PostedCanonicalRef        string
	PayloadDigest             string
	FieldProvenance           map[string]FieldProvenanceEntry
}

type pendingPostedDecision struct {
	OutcomeStatus      string
	LifecycleState     SourceRecordLifecycleState
	SourceRecordID     string
	CanonicalRecordRef string
	ShouldSettle       bool
	Conflict           *IngestItemConflict
}

// evaluatePendingPostedTransition executes the deterministic pending-to-posted
// SourceRecord lifecycle state machine against ov, staging any SourceRecord
// updates on success and returning a C11-compatible IngestItemConflict on
// mutated posted records or invalid transitions.
func evaluatePendingPostedTransition(ov *sourceRecordOverlay, in pendingPostedInput) (pendingPostedDecision, error) {
	recID, err := FormatSourceRecordID(in.SourceID, in.Domain, in.ExternalRecordID)
	if err != nil {
		return pendingPostedDecision{}, err
	}
	pendingRef := "source-record:" + recID
	existing, exists := ov.get(recID)

	switch in.IncomingStatus {
	case SourceRecordStatePending:
		if exists {
			switch existing.LifecycleState {
			case SourceRecordStatePending:
				if existing.TargetRef != in.TargetRef {
					return pendingPostedDecision{
						OutcomeStatus:  IngestItemStatusConflict,
						LifecycleState: existing.LifecycleState,
						SourceRecordID: recID,
						Conflict: &IngestItemConflict{
							Code:                  IngestConflictInvalidPendingTransition,
							FieldPath:             "/targetRef",
							ExistingSourceID:      existing.SourceID,
							ExistingAuthorityRank: existing.AuthorityRank,
							ExistingValue:         string(existing.TargetRef),
							ExistingObservedAt:    existing.ObservedAt,
							IncomingSourceID:      in.SourceID,
							IncomingAuthorityRank: in.AuthorityRank,
							IncomingValue:         string(in.TargetRef),
							IncomingObservedAt:    in.ObservedAt,
							ResolutionHint:        "Pending external record already belongs to a different targetRef; use a distinct externalRecordId.",
						},
					}, nil
				}
				if existing.PayloadDigest == in.PayloadDigest {
					return pendingPostedDecision{
						OutcomeStatus:      IngestItemStatusDuplicate,
						LifecycleState:     SourceRecordStatePending,
						SourceRecordID:     recID,
						CanonicalRecordRef: existing.CanonicalRecordRef,
					}, nil
				}
				updated := SourceRecord{
					ID:                 recID,
					SourceID:           in.SourceID,
					ExternalRecordID:   in.ExternalRecordID,
					TargetRef:          in.TargetRef,
					Domain:             in.Domain,
					LifecycleState:     SourceRecordStatePending,
					EffectiveDate:      in.EffectiveDate,
					AuthorizedDate:     firstNonEmpty(in.AuthorizedDate, existing.AuthorizedDate),
					ObservedAt:         in.ObservedAt,
					ImportedAt:         in.ImportedAt,
					SourceDocID:        in.SourceDocID,
					ValuationPolicy:    in.ValuationPolicy,
					AuthorityRank:      in.AuthorityRank,
					Amount:             cloneOtherAssetUSD(in.Amount),
					CanonicalRecordRef: pendingRef,
					PayloadDigest:      in.PayloadDigest,
					FieldProvenance:    cloneFieldProvenanceMap(in.FieldProvenance),
				}
				ov.stage(updated)
				return pendingPostedDecision{
					OutcomeStatus:      IngestItemStatusPendingRecorded,
					LifecycleState:     SourceRecordStatePending,
					SourceRecordID:     recID,
					CanonicalRecordRef: pendingRef,
				}, nil

			case SourceRecordStatePosted, SourceRecordStatePromoted, SourceRecordStateExpired, SourceRecordStateSuperseded:
				return pendingPostedDecision{
					OutcomeStatus:      IngestItemStatusIgnoredStalePending,
					LifecycleState:     existing.LifecycleState,
					SourceRecordID:     recID,
					CanonicalRecordRef: existing.CanonicalRecordRef,
				}, nil
			}
		}

		// Out-of-order posted-before-pending (Financial Case 1B): if a posted
		// record already claimed replacesPendingExternalId == in.ExternalRecordID,
		// ignore the late pending without writing a pending row.
		if promotedBy, alreadyPosted := ov.findPromotedByPending(in.SourceID, in.Domain, in.ExternalRecordID); alreadyPosted {
			return pendingPostedDecision{
				OutcomeStatus:      IngestItemStatusIgnoredStalePending,
				LifecycleState:     SourceRecordStatePromoted,
				SourceRecordID:     recID,
				CanonicalRecordRef: promotedBy.CanonicalRecordRef,
			}, nil
		}

		rec := SourceRecord{
			ID:                 recID,
			SourceID:           in.SourceID,
			ExternalRecordID:   in.ExternalRecordID,
			TargetRef:          in.TargetRef,
			Domain:             in.Domain,
			LifecycleState:     SourceRecordStatePending,
			EffectiveDate:      in.EffectiveDate,
			AuthorizedDate:     in.AuthorizedDate,
			ObservedAt:         in.ObservedAt,
			ImportedAt:         in.ImportedAt,
			SourceDocID:        in.SourceDocID,
			ValuationPolicy:    in.ValuationPolicy,
			AuthorityRank:      in.AuthorityRank,
			Amount:             cloneOtherAssetUSD(in.Amount),
			CanonicalRecordRef: pendingRef,
			PayloadDigest:      in.PayloadDigest,
			FieldProvenance:    cloneFieldProvenanceMap(in.FieldProvenance),
		}
		ov.stage(rec)
		return pendingPostedDecision{
			OutcomeStatus:      IngestItemStatusPendingRecorded,
			LifecycleState:     SourceRecordStatePending,
			SourceRecordID:     recID,
			CanonicalRecordRef: pendingRef,
		}, nil

	case SourceRecordStateExpired:
		if exists {
			switch existing.LifecycleState {
			case SourceRecordStatePending:
				if existing.TargetRef != in.TargetRef {
					return pendingPostedDecision{
						OutcomeStatus:  IngestItemStatusConflict,
						LifecycleState: existing.LifecycleState,
						SourceRecordID: recID,
						Conflict: &IngestItemConflict{
							Code:                  IngestConflictInvalidPendingTransition,
							FieldPath:             "/targetRef",
							ExistingSourceID:      existing.SourceID,
							ExistingAuthorityRank: existing.AuthorityRank,
							ExistingValue:         string(existing.TargetRef),
							ExistingObservedAt:    existing.ObservedAt,
							IncomingSourceID:      in.SourceID,
							IncomingAuthorityRank: in.AuthorityRank,
							IncomingValue:         string(in.TargetRef),
							IncomingObservedAt:    in.ObservedAt,
							ResolutionHint:        "Expired pending record must reference the same targetRef as the pending authorization.",
						},
					}, nil
				}
				expiredRec := existing
				expiredRec.LifecycleState = SourceRecordStateExpired
				expiredRec.ObservedAt = in.ObservedAt
				expiredRec.ImportedAt = in.ImportedAt
				if in.SourceDocID != "" {
					expiredRec.SourceDocID = in.SourceDocID
				}
				if in.Amount != nil {
					expiredRec.Amount = cloneOtherAssetUSD(in.Amount)
				}
				expiredRec.CanonicalRecordRef = pendingRef
				expiredRec.FieldProvenance = cloneFieldProvenanceMap(in.FieldProvenance)
				ov.stage(expiredRec)
				return pendingPostedDecision{
					OutcomeStatus:      IngestItemStatusExpired,
					LifecycleState:     SourceRecordStateExpired,
					SourceRecordID:     recID,
					CanonicalRecordRef: pendingRef,
				}, nil

			case SourceRecordStateExpired:
				return pendingPostedDecision{
					OutcomeStatus:      IngestItemStatusDuplicate,
					LifecycleState:     SourceRecordStateExpired,
					SourceRecordID:     recID,
					CanonicalRecordRef: existing.CanonicalRecordRef,
				}, nil

			default:
				return pendingPostedDecision{
					OutcomeStatus:  IngestItemStatusConflict,
					LifecycleState: existing.LifecycleState,
					SourceRecordID: recID,
					Conflict: &IngestItemConflict{
						Code:                  IngestConflictInvalidPendingTransition,
						FieldPath:             "/status",
						ExistingSourceID:      existing.SourceID,
						ExistingAuthorityRank: existing.AuthorityRank,
						ExistingValue:         string(existing.LifecycleState),
						ExistingObservedAt:    existing.ObservedAt,
						IncomingSourceID:      in.SourceID,
						IncomingAuthorityRank: in.AuthorityRank,
						IncomingValue:         string(SourceRecordStateExpired),
						IncomingObservedAt:    in.ObservedAt,
						ResolutionHint:        "Cannot expire a record that is already posted, promoted, or superseded.",
					},
				}, nil
			}
		}

		if promotedBy, alreadyPosted := ov.findPromotedByPending(in.SourceID, in.Domain, in.ExternalRecordID); alreadyPosted {
			return pendingPostedDecision{
				OutcomeStatus:  IngestItemStatusConflict,
				LifecycleState: SourceRecordStatePromoted,
				SourceRecordID: recID,
				Conflict: &IngestItemConflict{
					Code:                  IngestConflictInvalidPendingTransition,
					FieldPath:             "/status",
					ExistingSourceID:      promotedBy.SourceID,
					ExistingAuthorityRank: promotedBy.AuthorityRank,
					ExistingValue:         string(SourceRecordStatePromoted),
					ExistingObservedAt:    promotedBy.ObservedAt,
					IncomingSourceID:      in.SourceID,
					IncomingAuthorityRank: in.AuthorityRank,
					IncomingValue:         string(SourceRecordStateExpired),
					IncomingObservedAt:    in.ObservedAt,
					ResolutionHint:        "Pending external record was already promoted to a posted record and cannot be expired.",
				},
			}, nil
		}

		rec := SourceRecord{
			ID:                 recID,
			SourceID:           in.SourceID,
			ExternalRecordID:   in.ExternalRecordID,
			TargetRef:          in.TargetRef,
			Domain:             in.Domain,
			LifecycleState:     SourceRecordStateExpired,
			EffectiveDate:      in.EffectiveDate,
			AuthorizedDate:     in.AuthorizedDate,
			ObservedAt:         in.ObservedAt,
			ImportedAt:         in.ImportedAt,
			SourceDocID:        in.SourceDocID,
			ValuationPolicy:    in.ValuationPolicy,
			AuthorityRank:      in.AuthorityRank,
			Amount:             cloneOtherAssetUSD(in.Amount),
			CanonicalRecordRef: pendingRef,
			PayloadDigest:      in.PayloadDigest,
			FieldProvenance:    cloneFieldProvenanceMap(in.FieldProvenance),
		}
		ov.stage(rec)
		return pendingPostedDecision{
			OutcomeStatus:      IngestItemStatusExpired,
			LifecycleState:     SourceRecordStateExpired,
			SourceRecordID:     recID,
			CanonicalRecordRef: pendingRef,
		}, nil

	case SourceRecordStatePosted:
		if exists {
			switch existing.LifecycleState {
			case SourceRecordStatePosted:
				if existing.PayloadDigest == in.PayloadDigest && existing.TargetRef == in.TargetRef {
					return pendingPostedDecision{
						OutcomeStatus:      IngestItemStatusDuplicate,
						LifecycleState:     SourceRecordStatePosted,
						SourceRecordID:     recID,
						CanonicalRecordRef: existing.CanonicalRecordRef,
					}, nil
				}
				fieldPath, existingVal, incomingVal := diffMutatedPostedSourceRecord(existing, in)
				return pendingPostedDecision{
					OutcomeStatus:      IngestItemStatusConflict,
					LifecycleState:     SourceRecordStatePosted,
					SourceRecordID:     recID,
					CanonicalRecordRef: existing.CanonicalRecordRef,
					Conflict: &IngestItemConflict{
						Code:                  IngestConflictMutatedPostedRecord,
						FieldPath:             fieldPath,
						ExistingSourceID:      existing.SourceID,
						ExistingAuthorityRank: existing.AuthorityRank,
						ExistingValue:         existingVal,
						ExistingObservedAt:    existing.ObservedAt,
						IncomingSourceID:      in.SourceID,
						IncomingAuthorityRank: in.AuthorityRank,
						IncomingValue:         incomingVal,
						IncomingObservedAt:    in.ObservedAt,
						ResolutionHint:        "Posted record is immutable; record a bank correction or distinct adjustment transaction instead of mutating an already-settled externalRecordId.",
					},
				}, nil

			case SourceRecordStatePending:
				// Same-ID promotion (pending -> posted).
				if existing.TargetRef != in.TargetRef {
					return pendingPostedDecision{
						OutcomeStatus:  IngestItemStatusConflict,
						LifecycleState: existing.LifecycleState,
						SourceRecordID: recID,
						Conflict: &IngestItemConflict{
							Code:                  IngestConflictInvalidPendingTransition,
							FieldPath:             "/targetRef",
							ExistingSourceID:      existing.SourceID,
							ExistingAuthorityRank: existing.AuthorityRank,
							ExistingValue:         string(existing.TargetRef),
							ExistingObservedAt:    existing.ObservedAt,
							IncomingSourceID:      in.SourceID,
							IncomingAuthorityRank: in.AuthorityRank,
							IncomingValue:         string(in.TargetRef),
							IncomingObservedAt:    in.ObservedAt,
							ResolutionHint:        "Same-ID pending-to-posted promotion must target the same canonical account as the pending record.",
						},
					}, nil
				}
				if in.ReplacesPendingExternalID != "" {
					return pendingPostedDecision{
						OutcomeStatus:  IngestItemStatusConflict,
						LifecycleState: existing.LifecycleState,
						SourceRecordID: recID,
						Conflict: &IngestItemConflict{
							Code:                  IngestConflictInvalidPendingTransition,
							FieldPath:             "/replacesPendingExternalId",
							ExistingSourceID:      existing.SourceID,
							ExistingAuthorityRank: existing.AuthorityRank,
							ExistingValue:         existing.ExternalRecordID,
							ExistingObservedAt:    existing.ObservedAt,
							IncomingSourceID:      in.SourceID,
							IncomingAuthorityRank: in.AuthorityRank,
							IncomingValue:         in.ReplacesPendingExternalID,
							IncomingObservedAt:    in.ObservedAt,
							ResolutionHint:        "Omit replacesPendingExternalId when promoting an existing pending externalRecordId in place.",
						},
					}, nil
				}
				promotedRec := SourceRecord{
					ID:                 recID,
					SourceID:           in.SourceID,
					ExternalRecordID:   in.ExternalRecordID,
					TargetRef:          in.TargetRef,
					Domain:             in.Domain,
					LifecycleState:     SourceRecordStatePosted,
					EffectiveDate:      in.EffectiveDate,
					AuthorizedDate:     firstNonEmpty(in.AuthorizedDate, existing.AuthorizedDate),
					ObservedAt:         in.ObservedAt,
					ImportedAt:         in.ImportedAt,
					SourceDocID:        in.SourceDocID,
					ValuationPolicy:    in.ValuationPolicy,
					AuthorityRank:      in.AuthorityRank,
					Amount:             cloneOtherAssetUSD(in.Amount),
					CanonicalRecordRef: in.PostedCanonicalRef,
					PayloadDigest:      in.PayloadDigest,
					FieldProvenance:    cloneFieldProvenanceMap(in.FieldProvenance),
				}
				ov.stage(promotedRec)
				return pendingPostedDecision{
					OutcomeStatus:      IngestItemStatusPromoted,
					LifecycleState:     SourceRecordStatePosted,
					SourceRecordID:     recID,
					CanonicalRecordRef: in.PostedCanonicalRef,
					ShouldSettle:       true,
				}, nil

			default:
				return pendingPostedDecision{
					OutcomeStatus:  IngestItemStatusConflict,
					LifecycleState: existing.LifecycleState,
					SourceRecordID: recID,
					Conflict: &IngestItemConflict{
						Code:                  IngestConflictInvalidPendingTransition,
						FieldPath:             "/status",
						ExistingSourceID:      existing.SourceID,
						ExistingAuthorityRank: existing.AuthorityRank,
						ExistingValue:         string(existing.LifecycleState),
						ExistingObservedAt:    existing.ObservedAt,
						IncomingSourceID:      in.SourceID,
						IncomingAuthorityRank: in.AuthorityRank,
						IncomingValue:         string(SourceRecordStatePosted),
						IncomingObservedAt:    in.ObservedAt,
						ResolutionHint:        "Cannot transition an already promoted, expired, or superseded externalRecordId to posted.",
					},
				}, nil
			}
		}

		// New posted externalRecordId.
		if in.ReplacesPendingExternalID != "" {
			if in.ReplacesPendingExternalID == in.ExternalRecordID {
				return pendingPostedDecision{
					OutcomeStatus:  IngestItemStatusConflict,
					LifecycleState: SourceRecordStatePosted,
					SourceRecordID: recID,
					Conflict: &IngestItemConflict{
						Code:                  IngestConflictInvalidPendingTransition,
						FieldPath:             "/replacesPendingExternalId",
						IncomingSourceID:      in.SourceID,
						IncomingAuthorityRank: in.AuthorityRank,
						IncomingValue:         in.ReplacesPendingExternalID,
						IncomingObservedAt:    in.ObservedAt,
						ResolutionHint:        "replacesPendingExternalId must differ from externalRecordId; omit it for same-ID promotion.",
					},
				}, nil
			}
			prior, priorExists := ov.getByParts(in.SourceID, in.Domain, in.ReplacesPendingExternalID)
			if priorExists {
				if prior.LifecycleState != SourceRecordStatePending {
					return pendingPostedDecision{
						OutcomeStatus:  IngestItemStatusConflict,
						LifecycleState: prior.LifecycleState,
						SourceRecordID: recID,
						Conflict: &IngestItemConflict{
							Code:                  IngestConflictInvalidPendingTransition,
							FieldPath:             "/replacesPendingExternalId",
							ExistingSourceID:      prior.SourceID,
							ExistingAuthorityRank: prior.AuthorityRank,
							ExistingValue:         string(prior.LifecycleState),
							ExistingObservedAt:    prior.ObservedAt,
							IncomingSourceID:      in.SourceID,
							IncomingAuthorityRank: in.AuthorityRank,
							IncomingValue:         in.ReplacesPendingExternalID,
							IncomingObservedAt:    in.ObservedAt,
							ResolutionHint:        "Referenced pending externalRecordId is not in pending state and cannot be promoted again.",
						},
					}, nil
				}
				if prior.TargetRef != in.TargetRef {
					return pendingPostedDecision{
						OutcomeStatus:  IngestItemStatusConflict,
						LifecycleState: prior.LifecycleState,
						SourceRecordID: recID,
						Conflict: &IngestItemConflict{
							Code:                  IngestConflictInvalidPendingTransition,
							FieldPath:             "/targetRef",
							ExistingSourceID:      prior.SourceID,
							ExistingAuthorityRank: prior.AuthorityRank,
							ExistingValue:         string(prior.TargetRef),
							ExistingObservedAt:    prior.ObservedAt,
							IncomingSourceID:      in.SourceID,
							IncomingAuthorityRank: in.AuthorityRank,
							IncomingValue:         string(in.TargetRef),
							IncomingObservedAt:    in.ObservedAt,
							ResolutionHint:        "Posted record replacing a pending authorization must target the same canonical account.",
						},
					}, nil
				}
				priorPromoted := prior
				priorPromoted.LifecycleState = SourceRecordStatePromoted
				priorPromoted.PromotedToExternalID = in.ExternalRecordID
				priorPromoted.CanonicalRecordRef = in.PostedCanonicalRef
				priorPromoted.ObservedAt = in.ObservedAt
				priorPromoted.ImportedAt = in.ImportedAt
				if in.SourceDocID != "" {
					priorPromoted.SourceDocID = in.SourceDocID
				}
				ov.stage(priorPromoted)

				postedRec := SourceRecord{
					ID:                        recID,
					SourceID:                  in.SourceID,
					ExternalRecordID:          in.ExternalRecordID,
					TargetRef:                 in.TargetRef,
					Domain:                    in.Domain,
					LifecycleState:            SourceRecordStatePosted,
					ReplacesPendingExternalID: in.ReplacesPendingExternalID,
					EffectiveDate:             in.EffectiveDate,
					AuthorizedDate:            firstNonEmpty(in.AuthorizedDate, prior.AuthorizedDate),
					ObservedAt:                in.ObservedAt,
					ImportedAt:                in.ImportedAt,
					SourceDocID:               in.SourceDocID,
					ValuationPolicy:           in.ValuationPolicy,
					AuthorityRank:             in.AuthorityRank,
					Amount:                    cloneOtherAssetUSD(in.Amount),
					CanonicalRecordRef:        in.PostedCanonicalRef,
					PayloadDigest:             in.PayloadDigest,
					FieldProvenance:           cloneFieldProvenanceMap(in.FieldProvenance),
				}
				ov.stage(postedRec)
				return pendingPostedDecision{
					OutcomeStatus:      IngestItemStatusPromoted,
					LifecycleState:     SourceRecordStatePosted,
					SourceRecordID:     recID,
					CanonicalRecordRef: in.PostedCanonicalRef,
					ShouldSettle:       true,
				}, nil
			}

			// Check that no other posted record already claimed replacesPendingExternalId.
			if other, claimed := ov.findPromotedByPending(in.SourceID, in.Domain, in.ReplacesPendingExternalID); claimed {
				return pendingPostedDecision{
					OutcomeStatus:  IngestItemStatusConflict,
					LifecycleState: SourceRecordStatePosted,
					SourceRecordID: recID,
					Conflict: &IngestItemConflict{
						Code:                  IngestConflictInvalidPendingTransition,
						FieldPath:             "/replacesPendingExternalId",
						ExistingSourceID:      other.SourceID,
						ExistingAuthorityRank: other.AuthorityRank,
						ExistingValue:         other.ExternalRecordID,
						ExistingObservedAt:    other.ObservedAt,
						IncomingSourceID:      in.SourceID,
						IncomingAuthorityRank: in.AuthorityRank,
						IncomingValue:         in.ExternalRecordID,
						IncomingObservedAt:    in.ObservedAt,
						ResolutionHint:        "Another posted record already replaced this replacesPendingExternalId.",
					},
				}, nil
			}
		}

		// Fresh posted record (including out-of-order posted-before-pending Case 1B).
		postedRec := SourceRecord{
			ID:                        recID,
			SourceID:                  in.SourceID,
			ExternalRecordID:          in.ExternalRecordID,
			TargetRef:                 in.TargetRef,
			Domain:                    in.Domain,
			LifecycleState:            SourceRecordStatePosted,
			ReplacesPendingExternalID: in.ReplacesPendingExternalID,
			EffectiveDate:             in.EffectiveDate,
			AuthorizedDate:            in.AuthorizedDate,
			ObservedAt:                in.ObservedAt,
			ImportedAt:                in.ImportedAt,
			SourceDocID:               in.SourceDocID,
			ValuationPolicy:           in.ValuationPolicy,
			AuthorityRank:             in.AuthorityRank,
			Amount:                    cloneOtherAssetUSD(in.Amount),
			CanonicalRecordRef:        in.PostedCanonicalRef,
			PayloadDigest:             in.PayloadDigest,
			FieldProvenance:           cloneFieldProvenanceMap(in.FieldProvenance),
		}
		ov.stage(postedRec)
		return pendingPostedDecision{
			OutcomeStatus:      IngestItemStatusApplied,
			LifecycleState:     SourceRecordStatePosted,
			SourceRecordID:     recID,
			CanonicalRecordRef: in.PostedCanonicalRef,
			ShouldSettle:       true,
		}, nil

	default:
		return pendingPostedDecision{}, contractjson.At("status", fmt.Errorf("unsupported incoming lifecycle state %q", in.IncomingStatus))
	}
}

func diffMutatedPostedSourceRecord(existing SourceRecord, in pendingPostedInput) (fieldPath, existingVal, incomingVal string) {
	if existing.TargetRef != in.TargetRef {
		return "/targetRef", string(existing.TargetRef), string(in.TargetRef)
	}
	if existing.Amount != nil && in.Amount != nil && existing.Amount.Cents() != in.Amount.Cents() {
		return "/amount", existing.Amount.String(), in.Amount.String()
	}
	if existing.EffectiveDate != in.EffectiveDate {
		return "/effectiveDate", existing.EffectiveDate, in.EffectiveDate
	}
	return "/payload", existing.PayloadDigest, in.PayloadDigest
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

// isCanonicalBankPostingSHA256Ref reports whether ref is a deterministic PlanFi
// bank posting reference carrying a 64-character lowercase SHA-256 posting key
// ("bank-posting:norm/<hex64>" or "bank-posting:<hex64>"), which must not be
// misclassified as a 256-bit hexadecimal private key by ValidateNoSecretMaterial.
func isCanonicalBankPostingSHA256Ref(ref string) bool {
	if rest, ok := strings.CutPrefix(ref, "bank-posting:norm/"); ok {
		return isLowerHex64(rest)
	}
	if rest, ok := strings.CutPrefix(ref, "bank-posting:"); ok {
		return isLowerHex64(rest)
	}
	return false
}
