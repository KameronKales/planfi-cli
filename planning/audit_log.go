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
		domain:             "close-policy",
		revisionCollection: closePolicyRevisionCollection,
		keyPartNames:       []string{"id"},
		targetVersion:      ClosePolicySchemaVersion,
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
		domain:             "standing-authorization",
		revisionCollection: standingAuthorizationRevisionCollection,
		keyPartNames:       []string{"id"},
		targetVersion:      StandingAuthorizationSchemaVersion,
	},
	{
		domain:             "standing-authorization-usage",
		revisionCollection: standingAuthUsageRevisionCollection,
		keyPartNames:       []string{"id"},
		targetVersion:      StandingAuthorizationUsageSchemaVersion,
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
	policy     *CompiledVisibilityPolicy
	filterHash string
	hasAfter   bool
	afterEntry AuditLogEntry
}

func prepareAuditLogQuery(req AuditLogRequest) (preparedAuditLogQuery, error) {
	if err := req.Validate(); err != nil {
		return preparedAuditLogQuery{}, err
	}

	policy, err := ResolveRequestVisibilityPolicy(req.ViewScope, req.VisibilityPolicy, ViewScopeFull)
	if err != nil {
		return preparedAuditLogQuery{}, err
	}
	sources := auditLogSources
	if !policy.IsFull() {
		sources = make([]auditLogSource, 0, len(auditLogSources))
		for _, src := range auditLogSources {
			if policy.AllowsAuditDomain(src.domain) {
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
		policy:     policy,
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
		if policy.AllowsAuditDomain(src.domain) {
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
		afterEntry, err := decodeAuditLogCursor(req.After, q.filterHash, q.targetRef, q.policy)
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
	if preset, isPreset := q.policy.PresetScope(); isPreset {
		if preset != ViewScopeFull {
			writePart("viewScope", string(preset))
		}
	} else {
		writePart("viewScope", string(ViewScopeCustom))
		writePart("policyDigest", q.policy.Digest())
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

func decodeAuditLogCursor(token, expectedFilterHash string, targetFilter *AuditLogTargetRef, policy *CompiledVisibilityPolicy) (AuditLogEntry, error) {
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
	if !policy.AllowsAuditDomain(ref.Domain) {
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

type auditLogPolicyCaches struct {
	docAllowed        map[string]bool
	otherAssetAllowed map[string]bool
	instrumentAllowed map[string]bool
}

func newAuditLogPolicyCaches() auditLogPolicyCaches {
	return auditLogPolicyCaches{
		docAllowed:        make(map[string]bool),
		otherAssetAllowed: make(map[string]bool),
		instrumentAllowed: make(map[string]bool),
	}
}

func policyAllowsAllOtherAssetKinds(p *CompiledVisibilityPolicy) bool {
	return p != nil && len(p.otherAssetKinds) == len(allOtherAssetKinds)
}

func policyAllowsAllEstateInstrumentKinds(p *CompiledVisibilityPolicy) bool {
	return p != nil && len(p.estateInstrumentKinds) == len(allEstateInstrKinds)
}

func parseCivilDateYear(date string) (int, bool) {
	if err := storage.ValidateEffectiveAt(date); err != nil {
		return 0, false
	}
	year, err := strconv.Atoi(date[:4])
	if err != nil {
		return 0, false
	}
	return year, true
}

func auditLogAssetRefAllowed(policy *CompiledVisibilityPolicy, kind AssetRefKind, keyParts []string) bool {
	if !policy.HasAssetRefFilter() {
		return true
	}
	if len(keyParts) != 1 {
		return false
	}
	ref, err := FormatAssetRef(kind, keyParts[0])
	if err != nil {
		return false
	}
	return policy.AllowsAssetRef(ref)
}

// auditLogPolicyAllowsRow evaluates mixed-sensitivity domains, tax-scoped
// records, asset-mapped domains, and explicit evidence-ref opt-in under policy
// by inspecting only canonical discriminator/reference fields inside the read
// snapshot.
func auditLogPolicyAllowsRow(
	ctx context.Context,
	tx household.Reader,
	policy *CompiledVisibilityPolicy,
	domain string,
	entry AuditLogEntry,
	payload json.RawMessage,
	caches *auditLogPolicyCaches,
) (bool, error) {
	if policy.IsFull() {
		return true, nil
	}
	if !policy.AllowsAuditDomain(domain) {
		return false, nil
	}
	trimmed := bytes.TrimSpace(payload)
	emptyTombstone := entry.Status == EnvelopeStatusTombstoned && (len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")))
	switch domain {
	case "document-ref":
		if emptyTombstone {
			return false, nil
		}
		var p struct {
			Kind       DocumentKind `json:"kind"`
			POAType    POAType      `json:"poaType,omitempty"`
			TaxYear    int          `json:"taxYear,omitempty"`
			LinkedRefs []string     `json:"linkedRefs,omitempty"`
		}
		if err := json.Unmarshal(trimmed, &p); err != nil {
			return false, fmt.Errorf("audit log %s payload decode: %w", domain, err)
		}
		if !policy.AllowsDocumentRef(p.Kind, p.POAType) {
			return false, nil
		}
		if policy.HasTaxYearFilter() {
			if isTaxSpecificDocumentKind(p.Kind) {
				if p.TaxYear <= 0 || !policy.AllowsTaxYear(p.TaxYear) {
					return false, nil
				}
			} else if p.TaxYear > 0 && !policy.AllowsTaxYear(p.TaxYear) {
				return false, nil
			}
		}
		if policy.HasAssetRefFilter() {
			if len(entry.TargetRef.KeyParts) != 1 {
				return false, nil
			}
			docRef, refErr := FormatAssetRef(AssetRefDoc, entry.TargetRef.KeyParts[0])
			if refErr != nil || policy.IsDocumentRefExplicitlyDenied(docRef) {
				return false, nil
			}
			if policy.HasAllowAssetRefs() && !policy.IsAssetRefExplicitlyAllowed(docRef) {
				linkedMatch := false
				for _, rawRef := range p.LinkedRefs {
					if lr, err := ParseAssetRef(rawRef); err == nil && policy.AllowsAssetRef(lr) {
						linkedMatch = true
						break
					}
				}
				if !linkedMatch {
					return false, nil
				}
			}
		}
		return true, nil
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
		return policy.AllowsEstateInstrument(p.Kind), nil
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
		return policy.AllowsAdvisorContact(p.Role), nil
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
		return policy.AllowsDecisionRecord(p.Category), nil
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
		if !policy.AllowsOtherAsset(p.Kind) {
			return false, nil
		}
		return auditLogAssetRefAllowed(policy, AssetRefOther, entry.TargetRef.KeyParts), nil
	case "household-entity":
		return auditLogAssetRefAllowed(policy, AssetRefEntity, entry.TargetRef.KeyParts), nil
	case "real-estate-property":
		return auditLogAssetRefAllowed(policy, AssetRefProperty, entry.TargetRef.KeyParts), nil
	case "insurance-policy":
		return auditLogAssetRefAllowed(policy, AssetRefPolicy, entry.TargetRef.KeyParts), nil
	case "equity-grant":
		return auditLogAssetRefAllowed(policy, AssetRefGrant, entry.TargetRef.KeyParts), nil
	case "ownership-edge":
		if !policy.HasAssetRefFilter() {
			return true, nil
		}
		if len(entry.TargetRef.KeyParts) != 1 {
			return false, nil
		}
		ref, err := ParseAssetRef(entry.TargetRef.KeyParts[0])
		if err != nil {
			return false, nil
		}
		return policy.AllowsAssetRef(ref), nil
	case "tax-year-position":
		if !policy.HasTaxYearFilter() {
			return true, nil
		}
		var year int
		if !emptyTombstone {
			var p struct {
				TaxYear int `json:"taxYear"`
			}
			if err := json.Unmarshal(trimmed, &p); err != nil {
				return false, fmt.Errorf("audit log %s payload decode: %w", domain, err)
			}
			year = p.TaxYear
		}
		if year == 0 && len(entry.TargetRef.KeyParts) == 1 {
			parsed, err := strconv.Atoi(entry.TargetRef.KeyParts[0])
			if err == nil {
				year = parsed
			}
		}
		return policy.AllowsTaxYear(year), nil
	case "private-business-k1":
		if !policy.HasTaxYearFilter() {
			return true, nil
		}
		if emptyTombstone {
			return false, nil
		}
		var p struct {
			TaxYear int `json:"taxYear"`
		}
		if err := json.Unmarshal(trimmed, &p); err != nil {
			return false, fmt.Errorf("audit log %s payload decode: %w", domain, err)
		}
		return p.TaxYear > 0 && policy.AllowsTaxYear(p.TaxYear), nil
	case "hsa-receipt":
		if !policy.HasTaxYearFilter() {
			return true, nil
		}
		var serviceDate string
		if !emptyTombstone {
			var p struct {
				ServiceDate string `json:"serviceDate,omitempty"`
			}
			if err := json.Unmarshal(trimmed, &p); err != nil {
				return false, fmt.Errorf("audit log %s payload decode: %w", domain, err)
			}
			serviceDate = p.ServiceDate
		}
		if serviceDate == "" {
			serviceDate = entry.EffectiveAt
		}
		year, ok := parseCivilDateYear(serviceDate)
		return ok && policy.AllowsTaxYear(year), nil
	case "evidence-ref":
		if emptyTombstone {
			return false, nil
		}
		var p struct {
			TargetRef string `json:"targetRef"`
		}
		if err := json.Unmarshal(trimmed, &p); err != nil {
			return false, fmt.Errorf("audit log %s payload decode: %w", domain, err)
		}
		return isAuditEvidenceTargetAllowed(ctx, tx, policy, p.TargetRef, caches)
	default:
		return true, nil
	}
}

func isAuditEvidenceTargetAllowed(
	ctx context.Context,
	tx household.Reader,
	policy *CompiledVisibilityPolicy,
	rawTarget string,
	caches *auditLogPolicyCaches,
) (bool, error) {
	canonRef, kind, id, err := parseEvidenceTargetRefParts(rawTarget)
	if err != nil {
		return false, nil
	}
	switch kind {
	case EvidenceTargetBank, EvidenceTargetCard:
		if !policy.AllowsFieldGroup(VisibilityFieldBankRegister) || policy.HasAllowAssetRefs() {
			return false, nil
		}
		return true, nil
	case EvidenceTargetAccount:
		if !policy.AllowsDomain("investment-account") {
			return false, nil
		}
		if policy.HasAssetRefFilter() {
			assetRef, ok := canonRef.AssetRef()
			if !ok || !policy.AllowsAssetRef(assetRef) {
				return false, nil
			}
		}
		return true, nil
	case EvidenceTargetLoan:
		if !policy.AllowsDomain("lender-loan") || policy.HasAllowAssetRefs() {
			return false, nil
		}
		return true, nil
	case EvidenceTargetProperty:
		if !policy.AllowsAuditDomain("real-estate-property") {
			return false, nil
		}
		if policy.HasAssetRefFilter() {
			assetRef, ok := canonRef.AssetRef()
			if !ok || !policy.AllowsAssetRef(assetRef) {
				return false, nil
			}
		}
		return true, nil
	case EvidenceTargetOther:
		if !policy.AllowsAuditDomain("other-asset") {
			return false, nil
		}
		if policy.HasAssetRefFilter() {
			assetRef, ok := canonRef.AssetRef()
			if !ok || !policy.AllowsAssetRef(assetRef) {
				return false, nil
			}
		}
		if policyAllowsAllOtherAssetKinds(policy) {
			return true, nil
		}
		return isAuditOtherAssetAllowed(ctx, tx, policy, id, caches)
	case EvidenceTargetGrant:
		if !policy.AllowsAuditDomain("equity-grant") {
			return false, nil
		}
		if policy.HasAssetRefFilter() {
			assetRef, ok := canonRef.AssetRef()
			if !ok || !policy.AllowsAssetRef(assetRef) {
				return false, nil
			}
		}
		return true, nil
	case EvidenceTargetEntity:
		if !policy.AllowsAuditDomain("household-entity") {
			return false, nil
		}
		if policy.HasAssetRefFilter() {
			assetRef, ok := canonRef.AssetRef()
			if !ok || !policy.AllowsAssetRef(assetRef) {
				return false, nil
			}
		}
		return true, nil
	case EvidenceTargetPolicy:
		if !policy.AllowsAuditDomain("insurance-policy") {
			return false, nil
		}
		if policy.HasAssetRefFilter() {
			assetRef, ok := canonRef.AssetRef()
			if !ok || !policy.AllowsAssetRef(assetRef) {
				return false, nil
			}
		}
		return true, nil
	case EvidenceTargetInstrument:
		if !policy.AllowsAuditDomain("estate-instrument") {
			return false, nil
		}
		if policyAllowsAllEstateInstrumentKinds(policy) && !policy.HasAllowAssetRefs() {
			return true, nil
		}
		return isAuditEstateInstrumentAllowed(ctx, tx, policy, id, caches)
	case EvidenceTargetOwnership:
		if !policy.AllowsAuditDomain("ownership-edge") {
			return false, nil
		}
		if policy.HasAssetRefFilter() {
			assetRef, err := ParseAssetRef(id)
			if err != nil || !policy.AllowsAssetRef(assetRef) {
				return false, nil
			}
		}
		return true, nil
	case EvidenceTargetMandate:
		if !policy.AllowsAuditDomain("household-mandate") || policy.HasAllowAssetRefs() {
			return false, nil
		}
		return true, nil
	case EvidenceTargetDoc:
		return isAuditSourceDocAllowed(ctx, tx, policy, id, caches)
	case EvidenceTargetTax:
		if !policy.AllowsAuditDomain("tax-year-position") {
			return false, nil
		}
		year, entityID, err := ParseTaxEvidenceTargetID(id)
		if err != nil {
			return false, nil
		}
		if policy.HasTaxYearFilter() && !policy.AllowsTaxYear(year) {
			return false, nil
		}
		if entityID != "" && policy.HasAssetRefFilter() {
			entityRef, err := FormatAssetRef(AssetRefEntity, entityID)
			if err != nil || !policy.AllowsAssetRef(entityRef) {
				return false, nil
			}
		}
		return true, nil
	case EvidenceTargetScenario:
		if !policy.AllowsAuditDomain("scenario") || policy.HasAllowAssetRefs() {
			return false, nil
		}
		return true, nil
	default:
		return false, nil
	}
}

func isAuditOtherAssetAllowed(
	ctx context.Context,
	tx household.Reader,
	policy *CompiledVisibilityPolicy,
	assetID string,
	caches *auditLogPolicyCaches,
) (bool, error) {
	if allowed, ok := caches.otherAssetAllowed[assetID]; ok {
		return allowed, nil
	}
	src := auditLogSourceByDomain["other-asset"]
	found := false
	allowed := true
	err := walkAuditRevisionCollection(ctx, tx, src.revisionCollection, []string{assetID}, func(row household.Record) error {
		entry, _, payload, err := decodeAuditLogRow(src, row)
		if err != nil {
			return err
		}
		found = true
		ok, err := auditLogPolicyAllowsRow(ctx, tx, policy, src.domain, entry, payload, caches)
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
		allowed = false
	}
	caches.otherAssetAllowed[assetID] = allowed
	return allowed, nil
}

func isAuditEstateInstrumentAllowed(
	ctx context.Context,
	tx household.Reader,
	policy *CompiledVisibilityPolicy,
	instID string,
	caches *auditLogPolicyCaches,
) (bool, error) {
	if allowed, ok := caches.instrumentAllowed[instID]; ok {
		return allowed, nil
	}
	src := auditLogSourceByDomain["estate-instrument"]
	found := false
	allowed := true
	err := walkAuditRevisionCollection(ctx, tx, src.revisionCollection, []string{instID}, func(row household.Record) error {
		entry, _, payload, err := decodeAuditLogRow(src, row)
		if err != nil {
			return err
		}
		found = true
		ok, err := auditLogPolicyAllowsRow(ctx, tx, policy, src.domain, entry, payload, caches)
		if err != nil {
			return err
		}
		if !ok {
			allowed = false
			return nil
		}
		if policy.HasAllowAssetRefs() {
			var p struct {
				SubjectRefs []string `json:"subjectRefs,omitempty"`
			}
			trimmed := bytes.TrimSpace(payload)
			if err := json.Unmarshal(trimmed, &p); err != nil {
				return fmt.Errorf("audit log %s payload decode: %w", src.domain, err)
			}
			subjectMatch := false
			for _, rawRef := range p.SubjectRefs {
				if sr, err := ParseAssetRef(rawRef); err == nil && policy.AllowsAssetRef(sr) {
					subjectMatch = true
					break
				}
			}
			if !subjectMatch {
				allowed = false
			}
		}
		return nil
	})
	if err != nil {
		return false, err
	}
	if !found {
		allowed = false
	}
	caches.instrumentAllowed[instID] = allowed
	return allowed, nil
}

func isAuditSourceDocAllowed(
	ctx context.Context,
	tx household.Reader,
	policy *CompiledVisibilityPolicy,
	docID string,
	caches *auditLogPolicyCaches,
) (bool, error) {
	if docID == "" || policy.IsFull() {
		return true, nil
	}
	if allowed, ok := caches.docAllowed[docID]; ok {
		return allowed, nil
	}
	if !policy.AllowsAuditDomain("document-ref") {
		caches.docAllowed[docID] = false
		return false, nil
	}
	if docRef, err := FormatAssetRef(AssetRefDoc, docID); err == nil && policy.IsDocumentRefExplicitlyDenied(docRef) {
		caches.docAllowed[docID] = false
		return false, nil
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
		ok, err := auditLogPolicyAllowsRow(ctx, tx, policy, docSrc.domain, entry, payload, caches)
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
		// Fail closed for policies that restrict DocumentKind, taxYears, or
		// allowAssetRefs; policies permitting all DocumentKinds without
		// tax-year or asset-ref allowlist restrictions retain unlinked
		// sourceDocId provenance strings (preserving spouse/executor parity).
		allowed = policy.AllowsAllDocumentKinds() && !policy.HasTaxYearFilter() && !policy.HasAllowAssetRefs()
	}
	caches.docAllowed[docID] = allowed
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
	if q.policy.HasEffectiveRange() && !q.policy.AllowsTimestamp(recordedUTC) {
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
// [recordedFrom, recordedUntil) narrowed by any active VisibilityPolicy
// effectiveRange), include active, superseded, and tombstoned revisions with
// absent provenance omitted cleanly, sort ascending by (recordedAt, domain,
// keyParts byte order, numeric revision), emit strictly metadata-only entries
// (zero payload PII, local URIs, or contact details), paginate losslessly via
// an opaque filter- and PolicyDigest-bound exclusive cursor (default limit 50,
// range 1..200), always populate deterministic coveredDomains matching exact
// policy-allowed domains even on zero matches, and fail closed without
// returning partial results on any corrupt or unsupported schema-version
// envelope in the queried history.
func (h *Household) AuditLog(ctx context.Context, req AuditLogRequest) (AuditLogResult, error) {
	query, err := prepareAuditLogQuery(req)
	if err != nil {
		return AuditLogResult{}, err
	}
	res, err := transaction(ctx, h.db.View, func(tx household.Reader) (AuditLogResult, error) {
		return auditLogTx(ctx, tx, query)
	})
	if err != nil {
		return AuditLogResult{}, SanitizeErrorForPolicy(query.policy, err)
	}
	return res, nil
}

func auditLogTx(ctx context.Context, tx household.Reader, query preparedAuditLogQuery) (AuditLogResult, error) {
	matches := make([]AuditLogEntry, 0)
	var prefix []string
	if query.targetRef != nil {
		prefix = query.targetRef.KeyParts
	}
	var caches auditLogPolicyCaches
	if !query.policy.IsFull() {
		caches = newAuditLogPolicyCaches()
	}

	for _, src := range query.sources {
		err := walkAuditRevisionCollection(ctx, tx, src.revisionCollection, prefix, func(row household.Record) error {
			entry, recordedUTC, payload, err := decodeAuditLogRow(src, row)
			if err != nil {
				return err
			}
			if !query.policy.IsFull() {
				allowed, err := auditLogPolicyAllowsRow(ctx, tx, query.policy, src.domain, entry, payload, &caches)
				if err != nil {
					return err
				}
				if !allowed {
					return nil
				}
				// Scrub disallowed provenance BEFORE filter matching to prevent
				// existence oracles via sourceDocId or proposalId filter probes.
				if !query.policy.AllowsFieldGroup(VisibilityFieldAuditProposalID) {
					entry.ProposalID = ""
				}
				if entry.SourceDocID != "" {
					docOK, err := isAuditSourceDocAllowed(ctx, tx, query.policy, entry.SourceDocID, &caches)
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

	coveredDomains := query.policy.AuditLogCoveredDomains()

	var scopeMeta *ScopeProjectionMeta
	if _, isPreset := query.policy.PresetScope(); !isPreset {
		meta, err := NewScopeProjectionMetaForPolicy(query.policy)
		if err != nil {
			return AuditLogResult{}, err
		}
		scopeMeta = &meta
	}

	return AuditLogResult{
		Entries:        matches,
		CoveredDomains: coveredDomains,
		NextCursor:     nextCursor,
		ScopeMeta:      scopeMeta,
	}, nil
}
