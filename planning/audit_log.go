package planning

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

const (
	auditLogCursorVersion = 1
	auditLogScanBatchSize = 128
)

// AuditLogDomainSpec describes one registered C0-format revision source
// covered by AuditLog, including its stable public domain identifier and
// ordered entity key-part layout.
type AuditLogDomainSpec struct {
	Domain       string
	KeyPartNames []string
}

type auditLogSource struct {
	domain             string
	revisionCollection string
	keyPartNames       []string
	targetVersion      int
}

// auditLogSources is the authoritative static registry of every C0-format
// revision collection landed across C0 (#771), C1 (#772), C2 (#773), C3
// (#774), C4 (#775), C5 (#776), C6 (#777), C7 (#778), A1 (#928), C10 (#936),
// C11 (#937), and C9/C11 (#942), ordered canonically by public domain ID.
// Non-envelope collections are intentionally excluded without fabricating history.
var auditLogSources = []auditLogSource{
	{
		domain:             "advisor-contact",
		revisionCollection: advisorContactRevisionCollection,
		keyPartNames:       []string{"id"},
		targetVersion:      documentSchemaVersion,
	},
	{
		domain:             "baseline-plan",
		revisionCollection: "v1/baselineplanrev",
		keyPartNames:       []string{"id"},
		targetVersion:      1,
	},
	{
		domain:             "change-proposal",
		revisionCollection: changeProposalRevisionCollection,
		keyPartNames:       []string{"id"},
		targetVersion:      ChangeProposalSchemaVersion,
	},
	{
		domain:             "data-source",
		revisionCollection: dataSourceRevisionCollection,
		keyPartNames:       []string{"id"},
		targetVersion:      DataSourceSchemaVersion,
	},
	{
		domain:             "decision-record",
		revisionCollection: decisionRecordRevisionCollection,
		keyPartNames:       []string{"id"},
		targetVersion:      DecisionRecordSchemaVersion,
	},
	{
		domain:             "document-ref",
		revisionCollection: documentRefRevisionCollection,
		keyPartNames:       []string{"id"},
		targetVersion:      documentSchemaVersion,
	},
	{
		domain:             "equity-grant",
		revisionCollection: equityGrantRevisionCollection,
		keyPartNames:       []string{"id"},
		targetVersion:      1,
	},
	{
		domain:             "estate-instrument",
		revisionCollection: estateInstrumentRevisionCollection,
		keyPartNames:       []string{"id"},
		targetVersion:      ownershipSchemaVersion,
	},
	{
		domain:             "evidence-ref",
		revisionCollection: evidenceRefRevisionCollection,
		keyPartNames:       []string{"id"},
		targetVersion:      EvidenceRefSchemaVersion,
	},
	{
		domain:             "exception-state",
		revisionCollection: exceptionStateRevisionCollection,
		keyPartNames:       []string{"fingerprint"},
		targetVersion:      ExceptionStateSchemaVersion,
	},
	{
		domain:             "extraction-intake",
		revisionCollection: extractionIntakeRevisionCollection,
		keyPartNames:       []string{"id"},
		targetVersion:      ExtractionIntakeSchemaVersion,
	},
	{
		domain:             "household-currency-record",
		revisionCollection: currencyRevisionCollection,
		keyPartNames:       []string{"kind", "id"},
		targetVersion:      1,
	},
	{
		domain:             "household-entity",
		revisionCollection: householdEntityRevisionCollection,
		keyPartNames:       []string{"id"},
		targetVersion:      ownershipSchemaVersion,
	},
	{
		domain:             "household-goal",
		revisionCollection: "v1/householdgoalrev",
		keyPartNames:       []string{"id"},
		targetVersion:      1,
	},
	{
		domain:             "household-life-event",
		revisionCollection: "v1/householdlifeeventrev",
		keyPartNames:       []string{"id"},
		targetVersion:      1,
	},
	{
		domain:             "household-mandate",
		revisionCollection: householdMandateRevisionCollection,
		keyPartNames:       []string{"id"},
		targetVersion:      HouseholdMandateSchemaVersion,
	},
	{
		domain:             "hsa-receipt",
		revisionCollection: hsaReceiptRevisionCollection,
		keyPartNames:       []string{"id"},
		targetVersion:      1,
	},
	{
		domain:             "insurance-policy",
		revisionCollection: insurancePolicyRevisionCollection,
		keyPartNames:       []string{"id"},
		targetVersion:      InsurancePolicySchemaVersion,
	},
	{
		domain:             "monthly-close",
		revisionCollection: monthlyCloseRevisionCollection,
		keyPartNames:       []string{"month"},
		targetVersion:      MonthlyCloseSchemaVersion,
	},
	{
		domain:             "other-asset",
		revisionCollection: otherAssetRevisionCollection,
		keyPartNames:       []string{"id"},
		targetVersion:      OtherAssetSchemaVersion,
	},
	{
		domain:             "ownership-edge",
		revisionCollection: ownershipEdgeRevisionCollection,
		keyPartNames:       []string{"assetRef"},
		targetVersion:      ownershipSchemaVersion,
	},
	{
		domain:             "private-business-k1",
		revisionCollection: privateBusinessK1RevisionCollection,
		keyPartNames:       []string{"id"},
		targetVersion:      PrivateBusinessK1SchemaVersion,
	},
	{
		domain:             "quote",
		revisionCollection: quoteRevisionCollection,
		keyPartNames:       []string{"symbol"},
		targetVersion:      1,
	},
	{
		domain:             "real-estate-property",
		revisionCollection: realEstateRevisionCollection,
		keyPartNames:       []string{"id"},
		targetVersion:      1,
	},
	{
		domain:             "scenario",
		revisionCollection: scenarioRevisionCollection,
		keyPartNames:       []string{"id"},
		targetVersion:      1,
	},
	{
		domain:             "source-record",
		revisionCollection: sourceRecordRevisionCollection,
		keyPartNames:       []string{"id"},
		targetVersion:      SourceRecordSchemaVersion,
	},
	{
		domain:             "sync-coverage",
		revisionCollection: syncCoverageRevisionCollection,
		keyPartNames:       []string{"id"},
		targetVersion:      SyncCoverageSchemaVersion,
	},
	{
		domain:             "tax-year-position",
		revisionCollection: taxYearPositionRevisionCollection,
		keyPartNames:       []string{"taxYear"},
		targetVersion:      TaxYearPositionSchemaVersion,
	},
}

var auditLogSourceByDomain = func() map[string]auditLogSource {
	m := make(map[string]auditLogSource, len(auditLogSources))
	for _, src := range auditLogSources {
		m[src.domain] = src
	}
	return m
}()

// AuditLogCoveredDomains returns the deterministic sorted list of all public
// domain identifiers enumerated by AuditLog.
func AuditLogCoveredDomains() []string {
	out := make([]string, len(auditLogSources))
	for i, src := range auditLogSources {
		out[i] = src.domain
	}
	return out
}

// AuditLogDomains returns the registered public domain specifications and key
// part layouts in deterministic ascending domain order.
func AuditLogDomains() []AuditLogDomainSpec {
	out := make([]AuditLogDomainSpec, len(auditLogSources))
	for i, src := range auditLogSources {
		out[i] = AuditLogDomainSpec{
			Domain:       src.domain,
			KeyPartNames: slices.Clone(src.keyPartNames),
		}
	}
	return out
}

type preparedAuditLogQuery struct {
	sources    []auditLogSource
	targetRef  *AuditLogTargetRef
	actorID    string
	sourceDoc  string
	proposalID string
	hasFrom    bool
	fromTime   time.Time
	hasUntil   bool
	untilTime  time.Time
	limit      int
	viewScope  ViewScope
	filterHash string
	hasAfter   bool
	afterEntry AuditLogEntry
}

func prepareAuditLogQuery(req AuditLogRequest) (preparedAuditLogQuery, error) {
	if err := req.Validate(); err != nil {
		return preparedAuditLogQuery{}, err
	}

	viewScope := req.EffectiveViewScope()
	sources := auditLogSources
	if viewScope != ViewScopeFull {
		sources = make([]auditLogSource, 0, len(auditLogSources))
		for _, src := range auditLogSources {
			if ScopeAllowsAuditDomain(viewScope, src.domain) {
				sources = append(sources, src)
			}
		}
	}

	q := preparedAuditLogQuery{
		sources:    sources,
		actorID:    req.ActorEntityID,
		sourceDoc:  req.SourceDocID,
		proposalID: req.ProposalID,
		limit:      req.EffectiveLimit(),
		viewScope:  viewScope,
	}

	if req.TargetRef != nil {
		src, ok := auditLogSourceByDomain[req.TargetRef.Domain]
		if !ok {
			return preparedAuditLogQuery{}, contractjson.At(
				"targetRef",
				contractjson.At("domain", fmt.Errorf("unknown audit log domain %q", req.TargetRef.Domain)),
			)
		}
		if len(req.TargetRef.KeyParts) != len(src.keyPartNames) {
			return preparedAuditLogQuery{}, contractjson.At(
				"targetRef",
				contractjson.At("keyParts", fmt.Errorf(
					"domain %q requires %d key part(s), got %d",
					src.domain,
					len(src.keyPartNames),
					len(req.TargetRef.KeyParts),
				)),
			)
		}
		targetCopy := AuditLogTargetRef{
			Domain:   req.TargetRef.Domain,
			KeyParts: slices.Clone(req.TargetRef.KeyParts),
		}
		q.targetRef = &targetCopy
		if ScopeAllowsAuditDomain(viewScope, src.domain) {
			q.sources = []auditLogSource{src}
		} else {
			q.sources = nil
		}
	}

	if req.RecordedFrom != "" {
		t, err := storage.ValidateRecordedAt(req.RecordedFrom)
		if err != nil {
			return preparedAuditLogQuery{}, contractjson.At("recordedFrom", err)
		}
		q.hasFrom = true
		q.fromTime = t
	}
	if req.RecordedUntil != "" {
		t, err := storage.ValidateRecordedAt(req.RecordedUntil)
		if err != nil {
			return preparedAuditLogQuery{}, contractjson.At("recordedUntil", err)
		}
		q.hasUntil = true
		q.untilTime = t
	}

	q.filterHash = computeAuditLogFilterHash(q)

	if req.After != "" {
		afterEntry, err := decodeAuditLogCursor(req.After, q.filterHash, q.targetRef, q.viewScope)
		if err != nil {
			return preparedAuditLogQuery{}, err
		}
		q.hasAfter = true
		q.afterEntry = afterEntry
	}

	return q, nil
}

func computeAuditLogFilterHash(q preparedAuditLogQuery) string {
	h := sha256.New()
	writePart := func(label, val string) {
		fmt.Fprintf(h, "%s:%d:%s\x00", label, len(val), val)
	}
	writePart("schema", "planfi-audit-log-cursor-v1")
	if q.targetRef == nil {
		writePart("target", "none")
	} else {
		writePart("target", "set")
		writePart("domain", q.targetRef.Domain)
		writePart("keyCount", strconv.Itoa(len(q.targetRef.KeyParts)))
		for _, part := range q.targetRef.KeyParts {
			writePart("keyPart", part)
		}
	}
	writePart("actor", q.actorID)
	writePart("source", q.sourceDoc)
	if q.proposalID != "" {
		writePart("proposal", q.proposalID)
	}
	if q.viewScope != ViewScopeFull {
		writePart("viewScope", string(q.viewScope))
	}
	if q.hasFrom {
		writePart("from", q.fromTime.UTC().Format(time.RFC3339Nano))
	} else {
		writePart("from", "")
	}
	if q.hasUntil {
		writePart("until", q.untilTime.UTC().Format(time.RFC3339Nano))
	} else {
		writePart("until", "")
	}
	return base64.RawURLEncoding.EncodeToString(h.Sum(nil))
}

type auditLogCursorPayload struct {
	Version    int      `json:"v"`
	FilterHash string   `json:"f"`
	RecordedAt string   `json:"t"`
	Domain     string   `json:"d"`
	KeyParts   []string `json:"k"`
	Revision   int64    `json:"r"`
}

func encodeAuditLogCursor(entry AuditLogEntry, filterHash string) (string, error) {
	recUTC, err := storage.ValidateRecordedAt(entry.RecordedAt)
	if err != nil {
		return "", fmt.Errorf("encode audit log cursor timestamp: %w", err)
	}
	rev, err := storage.ParseCanonicalRevision(entry.Revision.String())
	if err != nil {
		return "", fmt.Errorf("encode audit log cursor revision: %w", err)
	}
	raw, err := json.Marshal(auditLogCursorPayload{
		Version:    auditLogCursorVersion,
		FilterHash: filterHash,
		RecordedAt: recUTC.Format(time.RFC3339Nano),
		Domain:     entry.TargetRef.Domain,
		KeyParts:   entry.TargetRef.KeyParts,
		Revision:   rev,
	})
	if err != nil {
		return "", fmt.Errorf("encode audit log cursor: %w", err)
	}
	encoded := base64.RawURLEncoding.EncodeToString(raw)
	if len(encoded) > MaxDocumentURIBytes {
		return "", fmt.Errorf("encoded audit log cursor exceeds %d bytes", MaxDocumentURIBytes)
	}
	return encoded, nil
}

func decodeAuditLogCursor(token, expectedFilterHash string, targetFilter *AuditLogTargetRef, scope ViewScope) (AuditLogEntry, error) {
	decoded, err := base64.RawURLEncoding.Strict().DecodeString(token)
	if err != nil {
		return AuditLogEntry{}, contractjson.At("after", errors.New("malformed audit log cursor"))
	}
	var wire struct {
		Version    *int     `json:"v"`
		FilterHash *string  `json:"f"`
		RecordedAt *string  `json:"t"`
		Domain     *string  `json:"d"`
		KeyParts   []string `json:"k"`
		Revision   *int64   `json:"r"`
	}
	if err := contractjson.Object(decoded, &wire); err != nil {
		return AuditLogEntry{}, contractjson.At("after", errors.New("malformed audit log cursor"))
	}
	if wire.Version == nil || wire.FilterHash == nil || wire.RecordedAt == nil || wire.Domain == nil || wire.Revision == nil {
		return AuditLogEntry{}, contractjson.At("after", errors.New("malformed audit log cursor"))
	}
	if *wire.Version != auditLogCursorVersion {
		return AuditLogEntry{}, contractjson.At("after", fmt.Errorf("unsupported audit log cursor version %d", *wire.Version))
	}
	if *wire.FilterHash == "" {
		return AuditLogEntry{}, contractjson.At("after", errors.New("malformed audit log cursor"))
	}
	if *wire.Revision < 1 {
		return AuditLogEntry{}, contractjson.At("after", errors.New("malformed audit log cursor revision"))
	}
	recUTC, err := storage.ValidateRecordedAt(*wire.RecordedAt)
	if err != nil {
		return AuditLogEntry{}, contractjson.At("after", errors.New("malformed audit log cursor timestamp"))
	}
	ref := AuditLogTargetRef{
		Domain:   *wire.Domain,
		KeyParts: slices.Clone(wire.KeyParts),
	}
	if err := ref.Validate(); err != nil {
		return AuditLogEntry{}, contractjson.At("after", errors.New("malformed audit log cursor target"))
	}
	src, ok := auditLogSourceByDomain[ref.Domain]
	if !ok || len(ref.KeyParts) != len(src.keyPartNames) {
		return AuditLogEntry{}, contractjson.At("after", errors.New("malformed audit log cursor target"))
	}
	if !ScopeAllowsAuditDomain(scope, ref.Domain) {
		return AuditLogEntry{}, contractjson.At("after", errors.New("audit log cursor does not match query filters"))
	}
	if *wire.FilterHash != expectedFilterHash {
		return AuditLogEntry{}, contractjson.At("after", errors.New("audit log cursor does not match query filters"))
	}
	if targetFilter != nil && (ref.Domain != targetFilter.Domain || !slices.Equal(ref.KeyParts, targetFilter.KeyParts)) {
		return AuditLogEntry{}, contractjson.At("after", errors.New("audit log cursor does not match query filters"))
	}
	return AuditLogEntry{
		TargetRef:  ref,
		Revision:   RevisionFromInt64(*wire.Revision),
		RecordedAt: recUTC.Format(time.RFC3339Nano),
	}, nil
}

func walkAuditRevisionCollection(
	ctx context.Context,
	tx household.Reader,
	collection string,
	prefix []string,
	visit func(household.Record) error,
) error {
	opts := household.ScanOptions{
		Prefix: slices.Clone(prefix),
		Limit:  auditLogScanBatchSize,
	}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		rows, err := tx.Scan(collection, opts)
		if err != nil {
			return err
		}
		for _, row := range rows {
			if err := visit(row); err != nil {
				return err
			}
		}
		if len(rows) < opts.Limit {
			return nil
		}
		opts.After = rows[len(rows)-1].Parts
	}
}

func decodeAuditLogRow(src auditLogSource, row household.Record) (AuditLogEntry, time.Time, json.RawMessage, error) {
	wantParts := len(src.keyPartNames) + 1
	if len(row.Parts) != wantParts {
		return AuditLogEntry{}, time.Time{}, nil, fmt.Errorf(
			"audit log %s %v has %d key parts, want %d",
			src.domain,
			row.Parts,
			len(row.Parts),
			wantParts,
		)
	}
	entityParts := slices.Clone(row.Parts[:len(src.keyPartNames)])
	revKeyPart := row.Parts[len(src.keyPartNames)]
	keyRev, err := storage.ParseRevisionKey(revKeyPart)
	if err != nil {
		return AuditLogEntry{}, time.Time{}, nil, fmt.Errorf("audit log %s %v: %w", src.domain, row.Parts, err)
	}

	var rec storage.RevisionRecord
	if err := json.Unmarshal(row.Value, &rec); err != nil {
		return AuditLogEntry{}, time.Time{}, nil, fmt.Errorf("audit log %s %v: decode revision record: %w", src.domain, row.Parts, err)
	}
	if rec.Revision != keyRev {
		return AuditLogEntry{}, time.Time{}, nil, fmt.Errorf(
			"audit log %s %v: revision mismatch key=%d record=%d",
			src.domain,
			row.Parts,
			keyRev,
			rec.Revision,
		)
	}

	env, err := DecodeVersioned[json.RawMessage]([]byte(rec.Envelope), src.targetVersion, nil)
	if err != nil {
		return AuditLogEntry{}, time.Time{}, nil, fmt.Errorf("audit log %s %v: %w", src.domain, row.Parts, err)
	}
	envRev, err := storage.ParseCanonicalRevision(env.Revision.String())
	if err != nil {
		return AuditLogEntry{}, time.Time{}, nil, fmt.Errorf("audit log %s %v: %w", src.domain, row.Parts, err)
	}
	if envRev != keyRev {
		return AuditLogEntry{}, time.Time{}, nil, fmt.Errorf(
			"audit log %s %v: envelope revision mismatch key=%d envelope=%d",
			src.domain,
			row.Parts,
			keyRev,
			envRev,
		)
	}
	recordedUTC, err := storage.ValidateRecordedAt(env.RecordedAt)
	if err != nil {
		return AuditLogEntry{}, time.Time{}, nil, fmt.Errorf("audit log %s %v: %w", src.domain, row.Parts, err)
	}

	// Strictly metadata-only projection: payload bytes, URIs, and advisor contact
	// fields are intentionally never retained in AuditLogEntry.
	entry := AuditLogEntry{
		TargetRef: AuditLogTargetRef{
			Domain:   src.domain,
			KeyParts: entityParts,
		},
		Revision:      env.Revision,
		Status:        env.Status,
		EffectiveAt:   env.EffectiveAt,
		RecordedAt:    env.RecordedAt,
		ActorEntityID: env.ActorEntityID,
		SourceDocID:   env.SourceDocID,
		ProposalID:    env.ProposalID,
	}
	if err := entry.Validate(); err != nil {
		// Do not wrap contractjson.ErrInvalidInput: stored metadata corruption
		// is a storage integrity failure, not a caller invalid_input error.
		return AuditLogEntry{}, time.Time{}, nil, fmt.Errorf("audit log %s %v: invalid entry metadata: %v", src.domain, row.Parts, err)
	}
	return entry, recordedUTC, env.Payload, nil
}

// auditLogScopeAllowsRowPayload evaluates mixed-sensitivity domains
// (document-ref, estate-instrument, advisor-contact, decision-record,
// other-asset) under a restricted ViewScope by inspecting only the canonical
// discriminator field(s) inside the read snapshot.
func auditLogScopeAllowsRowPayload(scope ViewScope, domain string, status EnvelopeStatus, payload json.RawMessage) (bool, error) {
	if scope == ViewScopeFull {
		return true, nil
	}
	trimmed := bytes.TrimSpace(payload)
	emptyTombstone := status == EnvelopeStatusTombstoned && (len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")))
	switch domain {
	case "document-ref":
		if emptyTombstone {
			return false, nil
		}
		var p struct {
			Kind    DocumentKind `json:"kind"`
			POAType POAType      `json:"poaType,omitempty"`
		}
		if err := json.Unmarshal(trimmed, &p); err != nil {
			return false, fmt.Errorf("audit log %s payload decode: %w", domain, err)
		}
		return ScopeAllowsDocumentRef(scope, p.Kind, p.POAType), nil
	case "estate-instrument":
		if emptyTombstone {
			return false, nil
		}
		var p struct {
			Kind EstateInstrumentKind `json:"kind"`
		}
		if err := json.Unmarshal(trimmed, &p); err != nil {
			return false, fmt.Errorf("audit log %s payload decode: %w", domain, err)
		}
		return ScopeAllowsEstateInstrument(scope, p.Kind), nil
	case "advisor-contact":
		if emptyTombstone {
			return false, nil
		}
		var p struct {
			Role AdvisorRole `json:"role"`
		}
		if err := json.Unmarshal(trimmed, &p); err != nil {
			return false, fmt.Errorf("audit log %s payload decode: %w", domain, err)
		}
		return ScopeAllowsAdvisorContact(scope, p.Role), nil
	case "decision-record":
		if emptyTombstone {
			return false, nil
		}
		var p struct {
			Category DecisionCategory `json:"category"`
		}
		if err := json.Unmarshal(trimmed, &p); err != nil {
			return false, fmt.Errorf("audit log %s payload decode: %w", domain, err)
		}
		return ScopeAllowsDecisionRecord(scope, p.Category), nil
	case "other-asset":
		if emptyTombstone {
			return false, nil
		}
		var p struct {
			Kind OtherAssetKind `json:"kind"`
		}
		if err := json.Unmarshal(trimmed, &p); err != nil {
			return false, fmt.Errorf("audit log %s payload decode: %w", domain, err)
		}
		return ScopeAllowsOtherAsset(scope, p.Kind), nil
	default:
		return ScopeAllowsAuditDomain(scope, domain), nil
	}
}

func isAuditSourceDocAllowed(
	ctx context.Context,
	tx household.Reader,
	scope ViewScope,
	docID string,
	cache map[string]bool,
) (bool, error) {
	if docID == "" || scope == ViewScopeFull {
		return true, nil
	}
	if allowed, ok := cache[docID]; ok {
		return allowed, nil
	}
	docSrc := auditLogSourceByDomain["document-ref"]
	found := false
	allowed := true
	err := walkAuditRevisionCollection(ctx, tx, docSrc.revisionCollection, []string{docID}, func(row household.Record) error {
		entry, _, payload, err := decodeAuditLogRow(docSrc, row)
		if err != nil {
			return err
		}
		found = true
		ok, err := auditLogScopeAllowsRowPayload(scope, docSrc.domain, entry.Status, payload)
		if err != nil {
			return err
		}
		if !ok {
			allowed = false
		}
		return nil
	})
	if err != nil {
		return false, err
	}
	if !found {
		// Fail closed for scopes that restrict DocumentKind (cpa, estate_attorney,
		// insurance_broker); scopes permitting all 10 DocumentKinds retain
		// unlinked sourceDocId provenance strings.
		allowed = scopeAllowsAllDocumentKinds(scope)
	}
	cache[docID] = allowed
	return allowed, nil
}

func (q preparedAuditLogQuery) matches(entry AuditLogEntry, recordedUTC time.Time) bool {
	if q.targetRef != nil {
		if entry.TargetRef.Domain != q.targetRef.Domain || !slices.Equal(entry.TargetRef.KeyParts, q.targetRef.KeyParts) {
			return false
		}
	}
	if q.actorID != "" && entry.ActorEntityID != q.actorID {
		return false
	}
	if q.sourceDoc != "" && entry.SourceDocID != q.sourceDoc {
		return false
	}
	if q.proposalID != "" && entry.ProposalID != q.proposalID {
		return false
	}
	if q.hasFrom && recordedUTC.Before(q.fromTime) {
		return false
	}
	if q.hasUntil && !recordedUTC.Before(q.untilTime) {
		return false
	}
	if q.hasAfter && CompareAuditLogEntry(entry, q.afterEntry) <= 0 {
		return false
	}
	return true
}

// AuditLog deterministically queries immutable C0 revision envelopes across
// every registered C0, C1, C2, C3, C4, C5, C6, C7, A1, C10, and C11 household
// domain inside one read-only snapshot transaction.
//
// Results apply all supplied filters conjunctively (verbatim targetRef,
// actorEntityId, sourceDocId, proposalId, and half-open recordedAt in
// [recordedFrom, recordedUntil)), include active, superseded, and tombstoned
// revisions with absent provenance omitted cleanly, sort ascending by
// (recordedAt, domain, keyParts byte order, numeric revision), emit strictly
// metadata-only entries (zero payload PII, local URIs, or contact details),
// paginate losslessly via an opaque filter-bound exclusive cursor (default
// limit 50, range 1..200), always populate deterministic coveredDomains even
// on zero matches, and fail closed without returning partial results on any
// corrupt or unsupported schema-version envelope in the queried history.
func (h *Household) AuditLog(ctx context.Context, req AuditLogRequest) (AuditLogResult, error) {
	query, err := prepareAuditLogQuery(req)
	if err != nil {
		return AuditLogResult{}, err
	}
	res, err := transaction(ctx, h.db.View, func(tx household.Reader) (AuditLogResult, error) {
		return auditLogTx(ctx, tx, query)
	})
	if err != nil {
		return AuditLogResult{}, SanitizeErrorForScope(query.viewScope, err)
	}
	return res, nil
}

func auditLogTx(ctx context.Context, tx household.Reader, query preparedAuditLogQuery) (AuditLogResult, error) {
	matches := make([]AuditLogEntry, 0)
	var prefix []string
	if query.targetRef != nil {
		prefix = query.targetRef.KeyParts
	}
	var docAllowedCache map[string]bool
	if query.viewScope != ViewScopeFull {
		docAllowedCache = make(map[string]bool)
	}

	for _, src := range query.sources {
		err := walkAuditRevisionCollection(ctx, tx, src.revisionCollection, prefix, func(row household.Record) error {
			entry, recordedUTC, payload, err := decodeAuditLogRow(src, row)
			if err != nil {
				return err
			}
			if query.viewScope != ViewScopeFull {
				allowed, err := auditLogScopeAllowsRowPayload(query.viewScope, src.domain, entry.Status, payload)
				if err != nil {
					return err
				}
				if !allowed {
					return nil
				}
				// Scrub disallowed provenance BEFORE filter matching to prevent
				// existence oracles via sourceDocId or proposalId filter probes.
				if !ScopeAllowsAuditProposalID(query.viewScope) {
					entry.ProposalID = ""
				}
				if entry.SourceDocID != "" {
					docOK, err := isAuditSourceDocAllowed(ctx, tx, query.viewScope, entry.SourceDocID, docAllowedCache)
					if err != nil {
						return err
					}
					if !docOK {
						entry.SourceDocID = ""
					}
				}
			}
			if query.matches(entry, recordedUTC) {
				matches = append(matches, entry)
			}
			return nil
		})
		if err != nil {
			return AuditLogResult{}, err
		}
	}

	slices.SortFunc(matches, CompareAuditLogEntry)

	var nextCursor string
	if len(matches) > query.limit {
		page := matches[:query.limit]
		cursor, err := encodeAuditLogCursor(page[len(page)-1], query.filterHash)
		if err != nil {
			return AuditLogResult{}, err
		}
		matches = page
		nextCursor = cursor
	}

	coveredDomains := AuditLogCoveredDomains()
	if query.viewScope != ViewScopeFull {
		coveredDomains = AuditLogCoveredDomainsForScope(query.viewScope)
	}

	return AuditLogResult{
		Entries:        matches,
		CoveredDomains: coveredDomains,
		NextCursor:     nextCursor,
	}, nil
}
