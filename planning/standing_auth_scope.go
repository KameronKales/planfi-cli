package planning

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

// StandingAuthorizationScope binds an immutable actor identity and single-sampled
// host-owned evaluation clock onto a *Household via
// Household.WithStandingAuthorizationScope (ADR-0007 INV-0007-03).
type StandingAuthorizationScope struct {
	ActorID     string
	EvalInstant func() time.Time
}

// Validate checks that s carries a valid actor identifier and a non-nil host
// evaluation clock provider. It deliberately does not invoke EvalInstant so
// scope construction never consumes a clock sample.
func (s StandingAuthorizationScope) Validate() error {
	if err := ValidateStandingAuthActorID(s.ActorID); err != nil {
		return contractjson.At("actorId", err)
	}
	if s.EvalInstant == nil {
		return contractjson.At("evalInstant", errors.New("evalInstant clock provider is required"))
	}
	return nil
}

// ParseStandingAuthAsOf parses a CLI/MCP --standing-auth-as-of value accepted
// as either a canonical YYYY-MM-DD civil date (converted to midnight UTC) or a
// strict RFC 3339 / RFC 3339 Nano timestamp with explicit timezone offset
// (normalized to UTC).
func ParseStandingAuthAsOf(raw string) (time.Time, error) {
	if strings.TrimSpace(raw) == "" {
		return time.Time{}, contractjson.Invalid(errors.New("standing-auth as-of must be YYYY-MM-DD or RFC 3339 timestamp"))
	}
	if raw != strings.TrimSpace(raw) {
		return time.Time{}, contractjson.Invalid(errors.New("standing-auth as-of must not contain leading or trailing whitespace"))
	}
	if err := ValidateNoSecretMaterial("", raw); err != nil {
		return time.Time{}, err
	}
	if len(raw) == len(time.DateOnly) {
		if err := storage.ValidateEffectiveAt(raw); err != nil {
			return time.Time{}, contractjson.Invalid(fmt.Errorf("invalid standing-auth as-of date: %w", err))
		}
		d, err := time.Parse(time.DateOnly, raw)
		if err != nil {
			return time.Time{}, contractjson.Invalid(fmt.Errorf("invalid standing-auth as-of date: %w", err))
		}
		return time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, time.UTC), nil
	}
	utc, err := storage.ValidateRecordedAt(raw)
	if err != nil {
		return time.Time{}, contractjson.Invalid(errors.New("standing-auth as-of must be YYYY-MM-DD or a valid RFC 3339 timestamp with explicit timezone offset"))
	}
	return utc, nil
}

// StandingAuthContext carries per-request standing-authorization binding on
// mutating operations. It intentionally omits asOf/asOfInstant: evaluation date,
// grant expiry, and cumulative periodKey accounting derive exclusively from the
// host-bound StandingAuthorizationScope clock (ADR-0007 INV-0007-03).
type StandingAuthContext struct {
	GrantID                string `json:"grantId"`
	ActorID                string `json:"actorId"`
	ExpectedSnapshotDigest string `json:"expectedSnapshotDigest,omitempty"`
	IdempotencyKey         string `json:"idempotencyKey,omitempty"`
}

// UnmarshalJSON strictly decodes StandingAuthContext, rejecting unknown fields
// (including any caller-supplied asOf or asOfInstant), duplicate keys, nulls,
// and explicit blank optional fields with RFC 6901 JSON Pointer errors.
func (c *StandingAuthContext) UnmarshalJSON(raw []byte) error {
	var wire struct {
		GrantID                string          `json:"grantId"`
		ActorID                string          `json:"actorId"`
		ExpectedSnapshotDigest json.RawMessage `json:"expectedSnapshotDigest,omitempty"`
		IdempotencyKey         json.RawMessage `json:"idempotencyKey,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	digest, err := decodeStandingAuthOptionalString("expectedSnapshotDigest", wire.ExpectedSnapshotDigest)
	if err != nil {
		return err
	}
	idempotencyKey, err := decodeStandingAuthOptionalString("idempotencyKey", wire.IdempotencyKey)
	if err != nil {
		return err
	}
	decoded := StandingAuthContext{
		GrantID:                wire.GrantID,
		ActorID:                wire.ActorID,
		ExpectedSnapshotDigest: digest,
		IdempotencyKey:         idempotencyKey,
	}
	canon, err := decoded.Canonical()
	if err != nil {
		return err
	}
	*c = canon
	return nil
}

// Validate checks StandingAuthContext invariants without mutating c.
func (c StandingAuthContext) Validate() error {
	_, err := c.Canonical()
	return err
}

// Canonical validates c and returns a copy.
func (c StandingAuthContext) Canonical() (StandingAuthContext, error) {
	if err := ValidateStandingAuthGrantID(c.GrantID); err != nil {
		return StandingAuthContext{}, contractjson.At("grantId", err)
	}
	if err := ValidateStandingAuthActorID(c.ActorID); err != nil {
		return StandingAuthContext{}, contractjson.At("actorId", err)
	}
	if c.ExpectedSnapshotDigest != "" {
		if err := ValidateDocumentSHA256(c.ExpectedSnapshotDigest); err != nil {
			return StandingAuthContext{}, contractjson.At("expectedSnapshotDigest", fmt.Errorf("expectedSnapshotDigest must be exactly %d lowercase hexadecimal characters [0-9a-f]", DocumentSHA256HexLen))
		}
	}
	if c.IdempotencyKey != "" {
		if !utf8.ValidString(c.IdempotencyKey) || strings.TrimSpace(c.IdempotencyKey) != c.IdempotencyKey ||
			len(c.IdempotencyKey) > StandingAuthMaxIdempotencyKeyBytes || strings.IndexFunc(c.IdempotencyKey, unicode.IsControl) >= 0 {
			return StandingAuthContext{}, contractjson.At("idempotencyKey", fmt.Errorf("idempotencyKey must be a trimmed single-line UTF-8 string of 1..%d bytes", StandingAuthMaxIdempotencyKeyBytes))
		}
		if err := ValidateNoCredentialMaterial("idempotencyKey", c.IdempotencyKey); err != nil {
			return StandingAuthContext{}, err
		}
	}
	return c, nil
}

// StandingAuthorizationError reports a fail-closed standing-authorization
// rejection from a mutating operation. It wraps ErrRevisionConflict for
// snapshot/proposal drift (Level 2) and ErrWriteNotPermitted for all other
// denials, host-scope violations, awaiting-evidence blocks, and materiality
// rejections.
type StandingAuthorizationError struct {
	Decision    StandingAuthorizationDecision
	ReasonCodes []string
	Evaluation  *EvaluateAuthorizationResult
	Cause       error
}

// Error formats the standing-authorization decision and sorted reason codes.
func (e *StandingAuthorizationError) Error() string {
	if e == nil {
		return ""
	}
	codes := strings.Join(e.ReasonCodes, ", ")
	if codes == "" {
		return fmt.Sprintf("standing authorization %s", e.Decision)
	}
	return fmt.Sprintf("standing authorization %s (%s)", e.Decision, codes)
}

// Unwrap returns the underlying sentinel error (ErrWriteNotPermitted or ErrRevisionConflict).
func (e *StandingAuthorizationError) Unwrap() error {
	if e == nil {
		return nil
	}
	if e.Cause != nil {
		return e.Cause
	}
	return ErrWriteNotPermitted
}

func standingAuthErrorCause(res EvaluateAuthorizationResult) error {
	if res.Decision == StandingAuthDecisionRequiresExplicitApproval {
		for _, code := range res.ReasonCodes {
			if code == StandingAuthReasonSnapshotDigestMismatch || code == StandingAuthReasonProposalStale {
				return ErrRevisionConflict
			}
		}
	}
	return ErrWriteNotPermitted
}

func newStandingAuthErrorFromEval(res EvaluateAuthorizationResult) error {
	evalCopy := res
	evalCopy.ReasonCodes = slices.Clone(res.ReasonCodes)
	return &StandingAuthorizationError{
		Decision:    res.Decision,
		ReasonCodes: slices.Clone(res.ReasonCodes),
		Evaluation:  &evalCopy,
		Cause:       standingAuthErrorCause(res),
	}
}

func newStandingAuthDeniedError(reasonCodes ...string) error {
	sorted := sortUniqueStrings(reasonCodes)
	return &StandingAuthorizationError{
		Decision:    StandingAuthDecisionDenied,
		ReasonCodes: sorted,
		Cause:       ErrWriteNotPermitted,
	}
}

// resolvedStandingAuthClock captures the single host-clock sample taken once at
// entry to a scoped operation and the immutable civil date + IANA timezone
// resolved once inside the transaction via ClosePolicy.ReportingTimezone
// (default "UTC").
type resolvedStandingAuthClock struct {
	EvalNow           time.Time
	AuthEvalDate      string
	ReportingTimezone string
}

func (s *StandingAuthorizationScope) sampleEvalInstant() (time.Time, error) {
	if s == nil || s.EvalInstant == nil {
		return time.Time{}, newStandingAuthDeniedError(StandingAuthReasonScopeRequired)
	}
	ts := s.EvalInstant()
	if ts.IsZero() {
		return time.Time{}, fmt.Errorf("%w: standing authorization EvalInstant returned zero time", ErrWriteNotPermitted)
	}
	utc := ts.UTC()
	if utc.Year() < 1 || utc.Year() > 9999 {
		return time.Time{}, fmt.Errorf("%w: standing authorization EvalInstant year must be in [1, 9999]", ErrWriteNotPermitted)
	}
	return utc, nil
}

func resolveStandingAuthClockTx(tx household.Reader, evalNow time.Time) (resolvedStandingAuthClock, error) {
	if evalNow.IsZero() {
		return resolvedStandingAuthClock{}, fmt.Errorf("%w: standing authorization EvalInstant returned zero time", ErrWriteNotPermitted)
	}
	policyEnv, hasPolicy, err := readActiveClosePolicyTx(tx)
	if err != nil {
		return resolvedStandingAuthClock{}, err
	}
	var policyPtr *ClosePolicy
	if hasPolicy {
		p := policyEnv.Payload
		policyPtr = &p
	}
	resolved, err := ResolveCloseInstant(evalNow, policyPtr)
	if err != nil {
		return resolvedStandingAuthClock{}, err
	}
	return resolvedStandingAuthClock{
		EvalNow:           evalNow.UTC(),
		AuthEvalDate:      resolved.AsOf,
		ReportingTimezone: resolved.ReportingTimezone,
	}, nil
}

func (h *Household) isStandingAuthScoped() bool {
	return h != nil && h.standingAuthScope != nil
}

// standingAuthScopedStore is the Layer 2 household.Store wrapper attached by
// Household.WithStandingAuthorizationScope. It prevents type-assertion unwrapping
// on View and fails closed with ErrWriteNotPermitted (forcing transaction
// rollback even if the caller swallows an error) whenever any Put or Delete
// targets a prohibited evidence, attestation, self-escalation, or
// financial-intent collection, writes acknowledged/snoozed ExceptionState rows,
// or deletes immutable StandingAuthorizationUsage receipts.
type standingAuthScopedStore struct {
	inner household.Store
}

func wrapStandingAuthScopedStore(s household.Store) household.Store {
	if s == nil {
		return nil
	}
	if _, ok := s.(*standingAuthScopedStore); ok {
		return s
	}
	return &standingAuthScopedStore{inner: s}
}

func (s *standingAuthScopedStore) View(ctx context.Context, fn func(household.Reader) error) error {
	return s.inner.View(ctx, func(r household.Reader) error {
		return fn(struct{ household.Reader }{r})
	})
}

func (s *standingAuthScopedStore) Update(ctx context.Context, fn func(household.Writer) error) error {
	return s.inner.Update(ctx, func(tx household.Writer) error {
		w := &standingAuthScopedWriter{inner: tx}
		err := fn(w)
		if w.violated.Load() {
			if err != nil {
				return err
			}
			return ErrWriteNotPermitted
		}
		return err
	})
}

func (s *standingAuthScopedStore) Close() error {
	return s.inner.Close()
}

type standingAuthScopedWriter struct {
	inner    household.Writer
	violated atomic.Bool
}

func (w *standingAuthScopedWriter) Get(k household.Key) ([]byte, error) {
	return w.inner.Get(k)
}

func (w *standingAuthScopedWriter) Scan(collection string, options household.ScanOptions) ([]household.Record, error) {
	return w.inner.Scan(collection, options)
}

func (w *standingAuthScopedWriter) Put(k household.Key, value []byte) error {
	if IsStandingAuthProhibitedKey(k) {
		w.violated.Store(true)
		return fmt.Errorf("%w: collection %q is prohibited under standing authorization", ErrWriteNotPermitted, k.Collection)
	}
	if isExceptionStateCollection(k.Collection) {
		if forbidden, err := exceptionStateWriteForbiddenUnderStandingAuth(value); err != nil || forbidden {
			w.violated.Store(true)
			return fmt.Errorf("%w: acknowledged or snoozed exception state writes are prohibited under standing authorization", ErrWriteNotPermitted)
		}
	}
	return w.inner.Put(k, value)
}

func (w *standingAuthScopedWriter) Delete(k household.Key) error {
	if IsStandingAuthProhibitedKey(k) ||
		isExceptionStateCollection(k.Collection) ||
		k.Collection == standingAuthUsageCurrentCollection ||
		k.Collection == standingAuthUsageRevisionCollection {
		w.violated.Store(true)
		return fmt.Errorf("%w: delete on collection %q is prohibited under standing authorization", ErrWriteNotPermitted, k.Collection)
	}
	return w.inner.Delete(k)
}

func isExceptionStateCollection(collection string) bool {
	return collection == "v1/exceptionstate" || collection == "v1/exceptionstaterev"
}

func exceptionStateWriteForbiddenUnderStandingAuth(rawRow []byte) (bool, error) {
	var stored storage.RevisionRecord
	if err := json.Unmarshal(rawRow, &stored); err != nil {
		return true, err
	}
	var env struct {
		Payload struct {
			Status ExceptionStatus `json:"status"`
		} `json:"payload"`
	}
	if err := json.Unmarshal([]byte(stored.Envelope), &env); err != nil {
		return true, err
	}
	switch env.Payload.Status {
	case ExceptionStatusAcknowledged, ExceptionStatusSnoozed:
		return true, nil
	default:
		return false, nil
	}
}

type standingAuthOpEvalParams struct {
	StandingAuth              *StandingAuthContext
	OperationClass            StandingAuthorizationClass
	OperationName             string
	DomainAsOf                string
	Domains                   []string
	ProposalDomains           []string
	ProposalID                string
	ProposalBaseDigest        string
	Accounts                  []SourceTargetRef
	Impact                    *Balance
	ExpectedSnapshotDigest    string
	SourceDocID               string
	EvidenceRefIDs            []string
	CompletenessStatus        string
	SourceAuthorityRank       *int
	IdempotencyKey            string
	ProhibitedSubGuardCode    string
	PreMutationSnapshotDigest string
}

// evaluateStandingAuthForOpTx enforces host-bound standing authorization inside
// an existing write transaction using the single-sampled clock resolved once
// for the operation. Returns the authorized EvaluateAuthorizationResult on
// success or a StandingAuthorizationError on any denial/drift/evidence/materiality failure.
func evaluateStandingAuthForOpTx(
	tx household.Reader,
	scope *StandingAuthorizationScope,
	clock *resolvedStandingAuthClock,
	params standingAuthOpEvalParams,
) (EvaluateAuthorizationResult, error) {
	if params.StandingAuth == nil {
		return EvaluateAuthorizationResult{}, newStandingAuthDeniedError(StandingAuthReasonScopeRequired)
	}
	if scope == nil || clock == nil {
		return EvaluateAuthorizationResult{}, newStandingAuthDeniedError(StandingAuthReasonScopeRequired)
	}

	expectedDigest := params.ExpectedSnapshotDigest
	if expectedDigest == "" {
		expectedDigest = params.StandingAuth.ExpectedSnapshotDigest
	}
	idemKey := params.IdempotencyKey
	if idemKey == "" {
		idemKey = params.StandingAuth.IdempotencyKey
	}

	evalReq := EvaluateAuthorizationRequest{
		GrantID:                params.StandingAuth.GrantID,
		ActorID:                params.StandingAuth.ActorID,
		OperationClass:         string(params.OperationClass),
		OperationName:          params.OperationName,
		Domains:                params.Domains,
		Accounts:               params.Accounts,
		Impact:                 params.Impact,
		ExpectedSnapshotDigest: expectedDigest,
		SourceDocID:            params.SourceDocID,
		EvidenceRefIDs:         params.EvidenceRefIDs,
		CompletenessStatus:     params.CompletenessStatus,
		SourceAuthorityRank:    params.SourceAuthorityRank,
		ProposalID:             params.ProposalID,
		IdempotencyKey:         idemKey,
	}
	evalOpts := evaluateAuthorizationOptions{
		HostScoped:                true,
		HostActorID:               scope.ActorID,
		HostEvalDate:              clock.AuthEvalDate,
		HostReportingTimezone:     clock.ReportingTimezone,
		RequireHostScope:          true,
		ProhibitedSubGuardCode:    params.ProhibitedSubGuardCode,
		DomainAsOf:                params.DomainAsOf,
		ProposalDomains:           params.ProposalDomains,
		ProposalBaseDigest:        params.ProposalBaseDigest,
		PreMutationSnapshotDigest: params.PreMutationSnapshotDigest,
	}
	evalRes, err := evaluateAuthorizationTx(tx, evalReq, evalOpts)
	if err != nil {
		return EvaluateAuthorizationResult{}, err
	}
	if evalRes.Decision != StandingAuthDecisionAuthorized {
		return evalRes, newStandingAuthErrorFromEval(evalRes)
	}
	return evalRes, nil
}

// recordStandingAuthUsageForEvalTx writes the immutable rev-1
// StandingAuthorizationUsage receipt inside the same h.db.Update transaction
// using the single-sampled host clock and authorized EvaluateAuthorizationResult.
func recordStandingAuthUsageForEvalTx(
	tx household.Writer,
	clock resolvedStandingAuthClock,
	evalRes EvaluateAuthorizationResult,
	actorID string,
	opClass StandingAuthorizationClass,
	opName string,
	idempotencyKey string,
	absImpact USD,
	targetRefs []string,
	actorEntityID, sourceDocID, proposalID string,
) (VersionedEnvelope[StandingAuthorizationUsage], error) {
	if evalRes.Decision != StandingAuthDecisionAuthorized {
		return VersionedEnvelope[StandingAuthorizationUsage]{}, newStandingAuthErrorFromEval(evalRes)
	}
	usageID, err := StandingAuthUsageID(evalRes.GrantID, evalRes.CumulativePeriodKey, opClass, idempotencyKey)
	if err != nil {
		return VersionedEnvelope[StandingAuthorizationUsage]{}, err
	}
	usage := StandingAuthorizationUsage{
		ID:             usageID,
		GrantID:        evalRes.GrantID,
		GrantRevision:  evalRes.PolicyVersion,
		PeriodKey:      evalRes.CumulativePeriodKey,
		ActorID:        actorID,
		OperationClass: opClass,
		OperationName:  opName,
		IdempotencyKey: idempotencyKey,
		AbsImpact:      absImpact,
		EvidenceDigest: evalRes.EvidenceDigest,
		TargetRefs:     sortUniqueStrings(targetRefs),
		RecordedAsOf:   clock.AuthEvalDate,
	}
	if len(usage.TargetRefs) == 0 {
		usage.TargetRefs = nil
	}
	return recordStandingAuthorizationUsageTx(tx, clock.EvalNow, usage, actorEntityID, sourceDocID, proposalID)
}

func cloneStandingAuthContext(src *StandingAuthContext) *StandingAuthContext {
	if src == nil {
		return nil
	}
	cp := *src
	return &cp
}

func decodeOptionalStandingAuthContext(field string, raw json.RawMessage) (*StandingAuthContext, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	trimmed := bytes.TrimSpace(raw)
	if bytes.Equal(trimmed, []byte("null")) {
		return nil, contractjson.At(field, fmt.Errorf("%s cannot be null", field))
	}
	var sa StandingAuthContext
	if err := json.Unmarshal(trimmed, &sa); err != nil {
		return nil, contractjson.At(field, err)
	}
	return &sa, nil
}
