package planning

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/big"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

const standingAuthEvidenceDigestDomain = "planfi-standing-auth-evidence-v1"

// StandingAuthorizationDecision is the closed 4-value verdict returned by
// EvaluateAuthorization (ADR-0007).
type StandingAuthorizationDecision string

const (
	StandingAuthDecisionAuthorized               StandingAuthorizationDecision = "authorized"
	StandingAuthDecisionDenied                   StandingAuthorizationDecision = "denied"
	StandingAuthDecisionAwaitingEvidence         StandingAuthorizationDecision = "awaiting_evidence"
	StandingAuthDecisionRequiresExplicitApproval StandingAuthorizationDecision = "requires_explicit_approval"
)

// IsValid reports whether d is one of the 4 canonical decision values.
func (d StandingAuthorizationDecision) IsValid() bool {
	switch d {
	case StandingAuthDecisionAuthorized,
		StandingAuthDecisionDenied,
		StandingAuthDecisionAwaitingEvidence,
		StandingAuthDecisionRequiresExplicitApproval:
		return true
	default:
		return false
	}
}

// String returns the wire string for d.
func (d StandingAuthorizationDecision) String() string { return string(d) }

// EvaluateAuthorizationRequest evaluates standing-authorization eligibility
// deterministically against one read-only household snapshot (ADR-0007).
type EvaluateAuthorizationRequest struct {
	GrantID                string            `json:"grantId,omitempty"`
	ActorID                string            `json:"actorId"`
	OperationClass         string            `json:"operationClass"`
	OperationName          string            `json:"operationName,omitempty"`
	AsOf                   string            `json:"asOf,omitempty"`
	AsOfInstant            string            `json:"asOfInstant,omitempty"`
	Domains                []string          `json:"domains,omitempty"`
	Accounts               []SourceTargetRef `json:"accounts,omitempty"`
	Impact                 *Balance          `json:"impact,omitempty"`
	ExpectedSnapshotDigest string            `json:"expectedSnapshotDigest,omitempty"`
	SourceDocID            string            `json:"sourceDocId,omitempty"`
	EvidenceRefIDs         []string          `json:"evidenceRefIds,omitempty"`
	CompletenessStatus     string            `json:"completenessStatus,omitempty"`
	SourceAuthorityRank    *int              `json:"sourceAuthorityRank,omitempty"`
	ProposalID             string            `json:"proposalId,omitempty"`
	IdempotencyKey         string            `json:"idempotencyKey,omitempty"`
}

// UnmarshalJSON strictly decodes EvaluateAuthorizationRequest.
func (r *EvaluateAuthorizationRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		GrantID                json.RawMessage `json:"grantId,omitempty"`
		ActorID                string          `json:"actorId"`
		OperationClass         string          `json:"operationClass"`
		OperationName          json.RawMessage `json:"operationName,omitempty"`
		AsOf                   json.RawMessage `json:"asOf,omitempty"`
		AsOfInstant            json.RawMessage `json:"asOfInstant,omitempty"`
		Domains                json.RawMessage `json:"domains,omitempty"`
		Accounts               json.RawMessage `json:"accounts,omitempty"`
		Impact                 json.RawMessage `json:"impact,omitempty"`
		ExpectedSnapshotDigest json.RawMessage `json:"expectedSnapshotDigest,omitempty"`
		SourceDocID            json.RawMessage `json:"sourceDocId,omitempty"`
		EvidenceRefIDs         json.RawMessage `json:"evidenceRefIds,omitempty"`
		CompletenessStatus     json.RawMessage `json:"completenessStatus,omitempty"`
		SourceAuthorityRank    json.RawMessage `json:"sourceAuthorityRank,omitempty"`
		ProposalID             json.RawMessage `json:"proposalId,omitempty"`
		IdempotencyKey         json.RawMessage `json:"idempotencyKey,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	grantID, err := decodeStandingAuthOptionalString("grantId", wire.GrantID)
	if err != nil {
		return err
	}
	operationName, err := decodeStandingAuthOptionalString("operationName", wire.OperationName)
	if err != nil {
		return err
	}
	asOf, err := decodeStandingAuthOptionalString("asOf", wire.AsOf)
	if err != nil {
		return err
	}
	asOfInstant, err := decodeStandingAuthOptionalString("asOfInstant", wire.AsOfInstant)
	if err != nil {
		return err
	}
	domains, err := decodeStrictStringSliceField(wire.Domains, false)
	if err != nil {
		return contractjson.At("domains", err)
	}
	rawAccounts, err := decodeStrictStringSliceField(wire.Accounts, false)
	if err != nil {
		return contractjson.At("accounts", err)
	}
	var accounts []SourceTargetRef
	if len(rawAccounts) > 0 {
		accounts = make([]SourceTargetRef, len(rawAccounts))
		for i, a := range rawAccounts {
			accounts[i] = SourceTargetRef(a)
		}
	}
	var impact *Balance
	if len(wire.Impact) > 0 {
		if bytes.Equal(bytes.TrimSpace(wire.Impact), []byte("null")) {
			return contractjson.At("impact", errors.New("impact cannot be null"))
		}
		var b Balance
		if err := json.Unmarshal(wire.Impact, &b); err != nil {
			return contractjson.At("impact", err)
		}
		impact = &b
	}
	expectedSnapshotDigest, err := decodeStandingAuthOptionalString("expectedSnapshotDigest", wire.ExpectedSnapshotDigest)
	if err != nil {
		return err
	}
	sourceDocID, err := decodeStandingAuthOptionalString("sourceDocId", wire.SourceDocID)
	if err != nil {
		return err
	}
	evidenceRefIDs, err := decodeStrictStringSliceField(wire.EvidenceRefIDs, false)
	if err != nil {
		return contractjson.At("evidenceRefIds", err)
	}
	completenessStatus, err := decodeStandingAuthOptionalString("completenessStatus", wire.CompletenessStatus)
	if err != nil {
		return err
	}
	var sourceAuthorityRank *int
	if len(wire.SourceAuthorityRank) > 0 {
		if bytes.Equal(bytes.TrimSpace(wire.SourceAuthorityRank), []byte("null")) {
			return contractjson.At("sourceAuthorityRank", errors.New("sourceAuthorityRank cannot be null"))
		}
		var rank int
		if err := json.Unmarshal(wire.SourceAuthorityRank, &rank); err != nil {
			return contractjson.At("sourceAuthorityRank", err)
		}
		sourceAuthorityRank = &rank
	}
	proposalID, err := decodeStandingAuthOptionalString("proposalId", wire.ProposalID)
	if err != nil {
		return err
	}
	idempotencyKey, err := decodeStandingAuthOptionalString("idempotencyKey", wire.IdempotencyKey)
	if err != nil {
		return err
	}

	decoded := EvaluateAuthorizationRequest{
		GrantID:                grantID,
		ActorID:                wire.ActorID,
		OperationClass:         wire.OperationClass,
		OperationName:          operationName,
		AsOf:                   asOf,
		AsOfInstant:            asOfInstant,
		Domains:                domains,
		Accounts:               accounts,
		Impact:                 impact,
		ExpectedSnapshotDigest: expectedSnapshotDigest,
		SourceDocID:            sourceDocID,
		EvidenceRefIDs:         evidenceRefIDs,
		CompletenessStatus:     completenessStatus,
		SourceAuthorityRank:    sourceAuthorityRank,
		ProposalID:             proposalID,
		IdempotencyKey:         idempotencyKey,
	}
	canon, err := decoded.Canonical()
	if err != nil {
		return err
	}
	*r = canon
	return nil
}

// Validate checks EvaluateAuthorizationRequest invariants without mutating r.
func (r EvaluateAuthorizationRequest) Validate() error {
	_, err := r.Canonical()
	return err
}

// Canonical validates r and returns a deep-cloned copy with sorted slices.
func (r EvaluateAuthorizationRequest) Canonical() (EvaluateAuthorizationRequest, error) {
	if r.GrantID != "" {
		if err := ValidateStandingAuthGrantID(r.GrantID); err != nil {
			return EvaluateAuthorizationRequest{}, contractjson.At("grantId", err)
		}
	}
	if err := ValidateStandingAuthActorID(r.ActorID); err != nil {
		return EvaluateAuthorizationRequest{}, contractjson.At("actorId", err)
	}
	if !isValidStandingAuthToken(r.OperationClass, StandingAuthMaxProhibitedBytes) {
		return EvaluateAuthorizationRequest{}, contractjson.At("operationClass", fmt.Errorf("operationClass must be 1..%d ASCII token characters", StandingAuthMaxProhibitedBytes))
	}
	if err := ValidateNoCredentialMaterial("operationClass", r.OperationClass); err != nil {
		return EvaluateAuthorizationRequest{}, err
	}
	if r.OperationName != "" {
		if !isValidStandingAuthToken(r.OperationName, StandingAuthMaxOpNameBytes) {
			return EvaluateAuthorizationRequest{}, contractjson.At("operationName", fmt.Errorf("operationName must be 1..%d ASCII token characters", StandingAuthMaxOpNameBytes))
		}
		if err := ValidateNoCredentialMaterial("operationName", r.OperationName); err != nil {
			return EvaluateAuthorizationRequest{}, err
		}
	}
	if r.AsOf != "" && r.AsOfInstant != "" {
		return EvaluateAuthorizationRequest{}, contractjson.At("asOfInstant", errors.New("asOf and asOfInstant are mutually exclusive; supply at most one"))
	}
	if r.AsOf != "" {
		if err := validateOtherAssetEffectiveAt(r.AsOf); err != nil {
			return EvaluateAuthorizationRequest{}, contractjson.At("asOf", err)
		}
	}
	if r.AsOfInstant != "" {
		if err := ValidateNoSecretMaterial("", r.AsOfInstant); err != nil {
			return EvaluateAuthorizationRequest{}, contractjson.At("asOfInstant", err)
		}
		if _, err := storage.ValidateRecordedAt(r.AsOfInstant); err != nil {
			return EvaluateAuthorizationRequest{}, contractjson.At("asOfInstant", errors.New("asOfInstant must be a valid RFC 3339 timestamp with explicit timezone offset"))
		}
	}

	var domainsOut []string
	if len(r.Domains) > 0 {
		var err error
		domainsOut, err = canonicalizeStandingAuthStrings("domains", r.Domains, func(s string) error {
			if !isValidStandingAuthToken(s, StandingAuthMaxDomainBytes) {
				return contractjson.Invalid(fmt.Errorf("domain must be 1..%d ASCII token characters", StandingAuthMaxDomainBytes))
			}
			return ValidateNoCredentialMaterial("", s)
		})
		if err != nil {
			return EvaluateAuthorizationRequest{}, err
		}
	}

	var accountsOut []SourceTargetRef
	if len(r.Accounts) > 0 {
		seen := make(map[SourceTargetRef]struct{}, len(r.Accounts))
		accountsOut = make([]SourceTargetRef, 0, len(r.Accounts))
		for i, rawRef := range r.Accounts {
			canonRef, _, _, err := parseSourceTargetRefParts(string(rawRef))
			if err != nil {
				return EvaluateAuthorizationRequest{}, contractjson.At("accounts", contractjson.At(strconv.Itoa(i), err))
			}
			if err := ValidateNoCredentialMaterial("", string(canonRef)); err != nil {
				return EvaluateAuthorizationRequest{}, contractjson.At("accounts", contractjson.At(strconv.Itoa(i), err))
			}
			if _, dup := seen[canonRef]; dup {
				return EvaluateAuthorizationRequest{}, contractjson.At("accounts", contractjson.At(strconv.Itoa(i), fmt.Errorf("duplicate accounts entry %q", canonRef)))
			}
			seen[canonRef] = struct{}{}
			accountsOut = append(accountsOut, canonRef)
		}
		slices.SortFunc(accountsOut, func(a, b SourceTargetRef) int {
			return strings.Compare(string(a), string(b))
		})
		accountsOut = slices.Clip(accountsOut)
	}

	var impactOut *Balance
	if r.Impact != nil {
		b := *r.Impact
		impactOut = &b
	}

	if r.ExpectedSnapshotDigest != "" {
		if err := ValidateDocumentSHA256(r.ExpectedSnapshotDigest); err != nil {
			return EvaluateAuthorizationRequest{}, contractjson.At("expectedSnapshotDigest", fmt.Errorf("expectedSnapshotDigest must be exactly %d lowercase hexadecimal characters [0-9a-f]", DocumentSHA256HexLen))
		}
	}
	if r.SourceDocID != "" {
		if err := ValidateDocumentID(r.SourceDocID); err != nil {
			return EvaluateAuthorizationRequest{}, contractjson.At("sourceDocId", err)
		}
		if err := ValidateNoCredentialMaterial("sourceDocId", r.SourceDocID); err != nil {
			return EvaluateAuthorizationRequest{}, err
		}
	}

	var evidenceIDsOut []string
	if len(r.EvidenceRefIDs) > 0 {
		var err error
		evidenceIDsOut, err = canonicalizeStandingAuthStrings("evidenceRefIds", r.EvidenceRefIDs, func(s string) error {
			if err := ValidateDocumentID(s); err != nil {
				return err
			}
			return ValidateNoCredentialMaterial("", s)
		})
		if err != nil {
			return EvaluateAuthorizationRequest{}, err
		}
	}

	if r.CompletenessStatus != "" && !IsValidCompletenessStatus(r.CompletenessStatus) {
		return EvaluateAuthorizationRequest{}, contractjson.At("completenessStatus", errors.New("unknown completenessStatus"))
	}
	if r.SourceAuthorityRank != nil && (*r.SourceAuthorityRank < StandingAuthMinAuthorityRank || *r.SourceAuthorityRank > StandingAuthMaxAuthorityRank) {
		return EvaluateAuthorizationRequest{}, contractjson.At("sourceAuthorityRank", fmt.Errorf("sourceAuthorityRank must be between %d and %d", StandingAuthMinAuthorityRank, StandingAuthMaxAuthorityRank))
	}
	if r.ProposalID != "" {
		if err := ValidateChangeProposalID(r.ProposalID); err != nil {
			return EvaluateAuthorizationRequest{}, contractjson.At("proposalId", err)
		}
	}
	if r.IdempotencyKey != "" {
		if !utf8.ValidString(r.IdempotencyKey) || strings.TrimSpace(r.IdempotencyKey) != r.IdempotencyKey ||
			len(r.IdempotencyKey) > StandingAuthMaxIdempotencyKeyBytes || strings.IndexFunc(r.IdempotencyKey, unicode.IsControl) >= 0 {
			return EvaluateAuthorizationRequest{}, contractjson.At("idempotencyKey", fmt.Errorf("idempotencyKey must be a trimmed single-line UTF-8 string of 1..%d bytes", StandingAuthMaxIdempotencyKeyBytes))
		}
		if err := ValidateNoCredentialMaterial("idempotencyKey", r.IdempotencyKey); err != nil {
			return EvaluateAuthorizationRequest{}, err
		}
	}

	return EvaluateAuthorizationRequest{
		GrantID:                r.GrantID,
		ActorID:                r.ActorID,
		OperationClass:         r.OperationClass,
		OperationName:          r.OperationName,
		AsOf:                   r.AsOf,
		AsOfInstant:            r.AsOfInstant,
		Domains:                domainsOut,
		Accounts:               accountsOut,
		Impact:                 impactOut,
		ExpectedSnapshotDigest: r.ExpectedSnapshotDigest,
		SourceDocID:            r.SourceDocID,
		EvidenceRefIDs:         evidenceIDsOut,
		CompletenessStatus:     r.CompletenessStatus,
		SourceAuthorityRank:    cloneIntPtr(r.SourceAuthorityRank),
		ProposalID:             r.ProposalID,
		IdempotencyKey:         r.IdempotencyKey,
	}, nil
}

// EvaluateAuthorizationResult is the deterministic verdict emitted by
// EvaluateAuthorization across all 6 precedence levels (ADR-0007).
type EvaluateAuthorizationResult struct {
	Decision                  StandingAuthorizationDecision `json:"decision"`
	GrantID                   string                        `json:"grantId,omitempty"`
	PolicyVersion             Revision                      `json:"policyVersion,omitempty"`
	PolicyDigest              string                        `json:"policyDigest,omitempty"`
	EvidenceDigest            string                        `json:"evidenceDigest"`
	ResolvedAsOf              string                        `json:"resolvedAsOf"`
	ResolvedReportingTimezone string                        `json:"resolvedReportingTimezone"`
	ReasonCodes               []string                      `json:"reasonCodes"`
	SingleOpImpact            Balance                       `json:"singleOpImpact"`
	SingleOpLimit             *USD                          `json:"singleOpLimit,omitempty"`
	CumulativePeriodKey       string                        `json:"cumulativePeriodKey,omitempty"`
	CumulativePeriodLimit     *USD                          `json:"cumulativePeriodLimit,omitempty"`
	PriorCumulativeUsed       USD                           `json:"priorCumulativeUsed"`
	ProjectedCumulativeUsed   Balance                       `json:"projectedCumulativeUsed"`
	TrustBoundaryNotice       string                        `json:"trustBoundaryNotice"`
}

// UnmarshalJSON strictly decodes EvaluateAuthorizationResult.
func (r *EvaluateAuthorizationResult) UnmarshalJSON(raw []byte) error {
	type wire EvaluateAuthorizationResult
	var out wire
	if err := contractjson.Object(raw, &out); err != nil {
		return err
	}
	res := EvaluateAuthorizationResult(out)
	if !res.Decision.IsValid() {
		return contractjson.At("decision", errors.New("unknown authorization decision"))
	}
	if err := ValidateDocumentSHA256(res.EvidenceDigest); err != nil {
		return contractjson.At("evidenceDigest", err)
	}
	if res.PolicyDigest != "" {
		if err := ValidateDocumentSHA256(res.PolicyDigest); err != nil {
			return contractjson.At("policyDigest", err)
		}
	}
	if err := validateOtherAssetEffectiveAt(res.ResolvedAsOf); err != nil {
		return contractjson.At("resolvedAsOf", err)
	}
	if strings.TrimSpace(res.ResolvedReportingTimezone) == "" {
		return contractjson.At("resolvedReportingTimezone", errors.New("resolvedReportingTimezone is required"))
	}
	if res.ReasonCodes == nil {
		return contractjson.At("reasonCodes", errors.New("reasonCodes must be a JSON array"))
	}
	if strings.TrimSpace(res.TrustBoundaryNotice) == "" {
		return contractjson.At("trustBoundaryNotice", errors.New("trustBoundaryNotice is required"))
	}
	*r = res
	return nil
}

// evaluateAuthorizationOptions carries host-bound scope and caller-provided
// sub-guard context into evaluateAuthorizationTx so downstream write slices
// reuse the exact same 6-level evaluator inside h.db.Update transactions.
type evaluateAuthorizationOptions struct {
	HostScoped                bool
	HostActorID               string
	HostEvalDate              string
	HostReportingTimezone     string
	RequireHostScope          bool
	ProhibitedSubGuardCode    string
	DomainAsOf                string
	ProposalDomains           []string
	ProposalBaseDigest        string
	PreMutationSnapshotDigest string
}

func sortUniqueStrings(in []string) []string {
	if len(in) == 0 {
		return []string{}
	}
	out := slices.Clone(in)
	slices.Sort(out)
	out = slices.Compact(out)
	return slices.Clip(out)
}

func computeStandingAuthPolicyDigest(grant StandingAuthorization) (string, error) {
	raw, err := json.Marshal(grant)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

func computeStandingAuthEvidenceDigest(
	resolvedAsOf, resolvedTZ string,
	req EvaluateAuthorizationRequest,
	liveSnapshotDigest string,
) (string, error) {
	doc := struct {
		Domain                  string            `json:"domain"`
		ResolvedAsOf            string            `json:"resolvedAsOf"`
		ResolvedReportingTZ     string            `json:"resolvedReportingTimezone"`
		ActorID                 string            `json:"actorId"`
		OperationClass          string            `json:"operationClass"`
		OperationName           string            `json:"operationName,omitempty"`
		Domains                 []string          `json:"domains,omitempty"`
		Accounts                []SourceTargetRef `json:"accounts,omitempty"`
		SourceDocID             string            `json:"sourceDocId,omitempty"`
		EvidenceRefIDs          []string          `json:"evidenceRefIds,omitempty"`
		CompletenessStatus      string            `json:"completenessStatus,omitempty"`
		SourceAuthorityRank     *int              `json:"sourceAuthorityRank,omitempty"`
		ProposalID              string            `json:"proposalId,omitempty"`
		HouseholdSnapshotDigest string            `json:"householdSnapshotDigest"`
	}{
		Domain:                  standingAuthEvidenceDigestDomain,
		ResolvedAsOf:            resolvedAsOf,
		ResolvedReportingTZ:     resolvedTZ,
		ActorID:                 req.ActorID,
		OperationClass:          req.OperationClass,
		OperationName:           req.OperationName,
		Domains:                 req.Domains,
		Accounts:                req.Accounts,
		SourceDocID:             req.SourceDocID,
		EvidenceRefIDs:          req.EvidenceRefIDs,
		CompletenessStatus:      req.CompletenessStatus,
		SourceAuthorityRank:     req.SourceAuthorityRank,
		ProposalID:              req.ProposalID,
		HouseholdSnapshotDigest: liveSnapshotDigest,
	}
	raw, err := json.Marshal(doc)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

func resolveSingleOpImpact(req EvaluateAuthorizationRequest) Balance {
	cls := StandingAuthorizationClass(req.OperationClass)
	if req.Impact != nil {
		v, known := req.Impact.Value()
		if !known {
			return Balance{}
		}
		cents := v.Cents()
		if cents == math.MinInt64 {
			return Balance{}
		}
		if cents < 0 {
			cents = -cents
		}
		return KnownBalance(USDFromCents(cents))
	}
	// Omitted impact: ungated classes default to $0.00; monetary classes stay unknown.
	if cls.IsValid() && !cls.ImpactRequired() {
		return KnownBalance(USDFromCents(0))
	}
	return Balance{}
}

func peekActiveGrantForEvaluationTx(
	tx household.Reader,
	req EvaluateAuthorizationRequest,
	cls StandingAuthorizationClass,
	resolvedAsOf string,
) (*VersionedEnvelope[StandingAuthorization], string, error) {
	if req.GrantID != "" {
		_, env, err := readActiveStandingAuthorization(tx, req.GrantID)
		if err != nil {
			if errors.Is(err, ErrNotFound) {
				return nil, StandingAuthReasonGrantNotFound, nil
			}
			return nil, "", err
		}
		return &env, "", nil
	}

	all, err := readActiveStandingAuthorizationsTx(tx)
	if err != nil {
		return nil, "", err
	}
	var matches []VersionedEnvelope[StandingAuthorization]
	for _, env := range all {
		g := env.Payload
		if g.RevokedAt != "" {
			continue
		}
		if resolvedAsOf < g.EffectiveFrom || resolvedAsOf > g.ExpiresAt {
			continue
		}
		if !slices.Contains(g.AuthorizedActors, req.ActorID) {
			continue
		}
		if _, ok := g.Limits[cls]; !ok {
			continue
		}
		matches = append(matches, env)
	}
	switch len(matches) {
	case 0:
		return nil, StandingAuthReasonGrantNotFound, nil
	case 1:
		return &matches[0], "", nil
	default:
		return nil, StandingAuthReasonAmbiguousGrantMatch, nil
	}
}

func evaluateAuthorizationTx(
	tx household.Reader,
	req EvaluateAuthorizationRequest,
	opts evaluateAuthorizationOptions,
) (EvaluateAuthorizationResult, error) {
	var zero EvaluateAuthorizationResult
	if tx == nil {
		return zero, contractjson.Invalid(errors.New("household reader is required"))
	}
	canonReq, err := req.Canonical()
	if err != nil {
		return zero, err
	}

	// Read active ClosePolicy (if any) to determine reporting timezone.
	policyEnv, hasPolicy, err := readActiveClosePolicyTx(tx)
	if err != nil {
		return zero, err
	}
	var policyPtr *ClosePolicy
	if hasPolicy {
		p := policyEnv.Payload
		policyPtr = &p
	}

	// Resolve evaluation date & reporting timezone without calling time.Now().
	var resolvedAsOf, resolvedTZ string
	dateOverrideMismatch := false
	if opts.HostScoped {
		if err := validateOtherAssetEffectiveAt(opts.HostEvalDate); err != nil {
			return zero, contractjson.At("asOf", err)
		}
		resolvedAsOf = opts.HostEvalDate
		resolvedTZ = opts.HostReportingTimezone
		if resolvedTZ == "" {
			tz, _, tzErr := resolveClosePolicyLocation(policyPtr)
			if tzErr != nil {
				return zero, tzErr
			}
			resolvedTZ = tz
		}
		if canonReq.AsOf != "" || canonReq.AsOfInstant != "" {
			callerResolved, resolveErr := ResolveCloseAsOfDate(canonReq.AsOf, canonReq.AsOfInstant, policyPtr)
			if resolveErr != nil {
				return zero, resolveErr
			}
			if callerResolved.AsOf != opts.HostEvalDate {
				dateOverrideMismatch = true
			}
		}
	} else {
		resolved, resolveErr := ResolveCloseAsOfDate(canonReq.AsOf, canonReq.AsOfInstant, policyPtr)
		if resolveErr != nil {
			return zero, resolveErr
		}
		resolvedAsOf = resolved.AsOf
		resolvedTZ = resolved.ReportingTimezone
	}

	liveSnapshotDigest := opts.PreMutationSnapshotDigest
	if liveSnapshotDigest == "" {
		state, err := stateSummaryTx(tx)
		if err != nil {
			return zero, err
		}
		liveSnapshotDigest = state.Digest
	}

	evidenceDigest, err := computeStandingAuthEvidenceDigest(resolvedAsOf, resolvedTZ, canonReq, liveSnapshotDigest)
	if err != nil {
		return zero, err
	}

	res := EvaluateAuthorizationResult{
		EvidenceDigest:            evidenceDigest,
		ResolvedAsOf:              resolvedAsOf,
		ResolvedReportingTimezone: resolvedTZ,
		ReasonCodes:               []string{},
		SingleOpImpact:            resolveSingleOpImpact(canonReq),
		PriorCumulativeUsed:       USDFromCents(0),
		ProjectedCumulativeUsed:   Balance{},
		TrustBoundaryNotice:       StandingAuthorizationTrustBoundaryNotice,
	}

	// Inspect staged ChangeProposal once if proposalId is supplied (reused in Level 1, 2, 3).
	var (
		proposalLoaded  bool
		proposalFound   bool
		proposalEnv     VersionedEnvelope[ChangeProposal]
		proposalDomains []string
	)
	if canonReq.ProposalID != "" {
		proposalLoaded = true
		_, propEnv, propErr := readActiveChangeProposal(tx, canonReq.ProposalID)
		if propErr == nil {
			proposalFound = true
			proposalEnv = propEnv
			seenDom := make(map[string]struct{}, len(propEnv.Payload.Operations))
			for _, op := range propEnv.Payload.Operations {
				if dom, ok := ChangeProposalOpDomain(op.Op); ok {
					if _, dup := seenDom[dom]; !dup {
						seenDom[dom] = struct{}{}
						proposalDomains = append(proposalDomains, dom)
					}
				}
			}
			slices.Sort(proposalDomains)
		} else if !errors.Is(propErr, ErrNotFound) {
			return zero, propErr
		}
	}

	cls := StandingAuthorizationClass(canonReq.OperationClass)
	isProposalEval := cls == StandingAuthClassRoutineProposalCommit || canonReq.OperationName == "commit-change-proposal"

	// =========================================================================
	// LEVEL 1 (denied): Hard Registry, Prohibitions, Evidence-Minting & Host Scope
	// =========================================================================
	var level1 []string

	// Host-scope invariants
	if opts.RequireHostScope && !opts.HostScoped {
		level1 = append(level1, StandingAuthReasonScopeRequired)
	}
	if opts.HostScoped {
		if canonReq.ActorID != opts.HostActorID {
			level1 = append(level1, StandingAuthReasonActorIdentityMismatch)
		}
		if dateOverrideMismatch {
			level1 = append(level1, StandingAuthReasonEvaluationDateOverrideProhibited)
		}
		if opts.DomainAsOf != "" && opts.DomainAsOf > opts.HostEvalDate {
			level1 = append(level1, StandingAuthReasonEvaluationDateExceedsHostClock)
		}
	}

	// Explicit sub-guard signal (e.g. ingest-normalized-batch.coverageUpdate != nil,
	// apply-merchant-rules non-empty ruleIds or scope == "all").
	if opts.ProhibitedSubGuardCode != "" {
		level1 = append(level1, opts.ProhibitedSubGuardCode)
	}

	// Operation class or permanent prohibited probe check
	if probeReason, isProbe := StandingAuthProhibitedProbeReason(canonReq.OperationClass); isProbe {
		level1 = append(level1, probeReason)
	} else if !cls.IsValid() {
		level1 = append(level1, StandingAuthReasonUnpermittedUnderStandingAuth)
	}

	// Operation name registry / prohibited probe check
	if canonReq.OperationName != "" {
		if probeReason, isProbe := StandingAuthProhibitedProbeReason(canonReq.OperationName); isProbe {
			level1 = append(level1, probeReason)
		} else if entry, ok := StandingAuthOpRegistryEntry(canonReq.OperationName); !ok {
			level1 = append(level1, StandingAuthReasonUnpermittedUnderStandingAuth)
		} else {
			switch entry.Disposition {
			case StandingAuthDispositionAlwaysDenied:
				level1 = append(level1, entry.DenyReason)
			case StandingAuthDispositionStagingOnly:
				level1 = append(level1, StandingAuthReasonUnpermittedUnderStandingAuth)
			case StandingAuthDispositionAllowClass:
				if cls.IsValid() && !slices.Contains(entry.AllowedClasses, cls) {
					level1 = append(level1, StandingAuthReasonOperationClassMismatch)
				}
			default:
				level1 = append(level1, StandingAuthReasonUnpermittedUnderStandingAuth)
			}
		}
	}

	// Domain prohibitions & ChangeProposal strict {"advisor-contact"} allowlist
	for _, dom := range canonReq.Domains {
		if isProposalEval {
			rule := StandingAuthChangeProposalDomainPolicy(dom)
			if !rule.Allowed {
				level1 = append(level1, rule.DenyReason)
			}
		} else if reason, prohibited := StandingAuthDomainProhibitionReason(dom); prohibited {
			level1 = append(level1, reason)
		}
	}
	for _, dom := range opts.ProposalDomains {
		rule := StandingAuthChangeProposalDomainPolicy(dom)
		if !rule.Allowed {
			level1 = append(level1, rule.DenyReason)
		}
	}
	if proposalFound && isProposalEval {
		for _, dom := range proposalDomains {
			rule := StandingAuthChangeProposalDomainPolicy(dom)
			if !rule.Allowed {
				level1 = append(level1, rule.DenyReason)
			}
		}
	}

	if len(level1) > 0 {
		res.Decision = StandingAuthDecisionDenied
		res.ReasonCodes = sortUniqueStrings(level1)
		return res, nil
	}

	// Resolve candidate grant once so Level 2 can inspect optional grant.SnapshotDigest
	// and Level 3 can verify lifecycle/scope without duplicating scans.
	grantEnv, grantLookupReason, err := peekActiveGrantForEvaluationTx(tx, canonReq, cls, resolvedAsOf)
	if err != nil {
		return zero, err
	}

	// =========================================================================
	// LEVEL 2 (requires_explicit_approval): Snapshot & Proposal Drift
	// =========================================================================
	var level2 []string
	if canonReq.ExpectedSnapshotDigest != "" && canonReq.ExpectedSnapshotDigest != liveSnapshotDigest {
		level2 = append(level2, StandingAuthReasonSnapshotDigestMismatch)
	}
	if grantEnv != nil && grantEnv.Payload.RevokedAt == "" &&
		grantEnv.Payload.SnapshotDigest != "" && grantEnv.Payload.SnapshotDigest != liveSnapshotDigest {
		policyDigest, dErr := computeStandingAuthPolicyDigest(grantEnv.Payload)
		if dErr != nil {
			return zero, dErr
		}
		res.GrantID = grantEnv.Payload.ID
		res.PolicyVersion = grantEnv.Revision
		res.PolicyDigest = policyDigest
		level2 = append(level2, StandingAuthReasonSnapshotDigestMismatch)
	}
	if proposalLoaded {
		if !proposalFound || proposalEnv.Payload.Status != ChangeProposalStatusPending {
			level2 = append(level2, StandingAuthReasonProposalStale)
		} else if opts.ProposalBaseDigest != "" && opts.ProposalBaseDigest != liveSnapshotDigest {
			level2 = append(level2, StandingAuthReasonProposalStale)
		} else {
			simNow, parseErr := time.Parse(time.DateOnly, resolvedAsOf)
			if parseErr != nil {
				return zero, parseErr
			}
			preview, valErr, fatalErr := simulateChangeProposalTx(
				tx,
				simNow.UTC(),
				proposalEnv.Payload.ID,
				proposalEnv.Payload.EffectiveAt,
				proposalEnv.Payload.SourceDocumentRefID,
				proposalEnv.ActorEntityID,
				proposalEnv.Payload.Operations,
			)
			if fatalErr != nil {
				return zero, fatalErr
			}
			if !preview.Valid || valErr != nil {
				level2 = append(level2, StandingAuthReasonProposalStale)
			}
		}
	}
	if len(level2) > 0 {
		res.Decision = StandingAuthDecisionRequiresExplicitApproval
		res.ReasonCodes = sortUniqueStrings(level2)
		return res, nil
	}

	// =========================================================================
	// LEVEL 3 (denied): Grant Lifecycle, Class & Target Scope
	// =========================================================================
	if grantEnv == nil {
		res.Decision = StandingAuthDecisionDenied
		res.ReasonCodes = []string{grantLookupReason}
		return res, nil
	}

	grant := grantEnv.Payload
	policyDigest, err := computeStandingAuthPolicyDigest(grant)
	if err != nil {
		return zero, err
	}
	res.GrantID = grant.ID
	res.PolicyVersion = grantEnv.Revision
	res.PolicyDigest = policyDigest

	var level3 []string
	if grant.RevokedAt != "" {
		level3 = append(level3, StandingAuthReasonGrantRevoked)
	}
	if resolvedAsOf < grant.EffectiveFrom {
		level3 = append(level3, StandingAuthReasonGrantNotYetEffective)
	}
	if resolvedAsOf > grant.ExpiresAt {
		level3 = append(level3, StandingAuthReasonGrantExpired)
	}
	classLimit, classPermitted := grant.Limits[cls]
	if !classPermitted {
		level3 = append(level3, StandingAuthReasonOperationClassNotPermitted)
	}
	if !slices.Contains(grant.AuthorizedActors, canonReq.ActorID) {
		level3 = append(level3, StandingAuthReasonActorNotAuthorized)
	}

	// Domain scope check: when grant restricts PermittedDomains, every target
	// domain must be present and within PermittedDomains (fail closed if none).
	effectiveDomains := canonReq.Domains
	if len(effectiveDomains) == 0 && len(opts.ProposalDomains) > 0 {
		effectiveDomains = opts.ProposalDomains
	}
	if len(effectiveDomains) == 0 && len(proposalDomains) > 0 {
		effectiveDomains = proposalDomains
	}
	if len(grant.PermittedDomains) > 0 {
		if len(effectiveDomains) == 0 {
			level3 = append(level3, StandingAuthReasonDomainNotPermitted)
		} else {
			for _, dom := range effectiveDomains {
				if !slices.Contains(grant.PermittedDomains, dom) {
					level3 = append(level3, StandingAuthReasonDomainNotPermitted)
					break
				}
			}
		}
	}

	// Account scope check: when grant restricts PermittedAccounts, every target
	// account must be present and within PermittedAccounts (fail closed if none).
	if len(grant.PermittedAccounts) > 0 {
		if len(canonReq.Accounts) == 0 {
			level3 = append(level3, StandingAuthReasonAccountNotPermitted)
		} else {
			for _, acct := range canonReq.Accounts {
				if !slices.Contains(grant.PermittedAccounts, acct) {
					level3 = append(level3, StandingAuthReasonAccountNotPermitted)
					break
				}
			}
		}
	}

	// Check any custom extra ProhibitedActions declared on the grant itself.
	if slices.Contains(grant.ProhibitedActions, canonReq.OperationClass) ||
		(canonReq.OperationName != "" && slices.Contains(grant.ProhibitedActions, canonReq.OperationName)) {
		level3 = append(level3, StandingAuthReasonProhibitedAction)
	}

	if len(level3) > 0 {
		res.Decision = StandingAuthDecisionDenied
		res.ReasonCodes = sortUniqueStrings(level3)
		return res, nil
	}

	// Pre-populate per-class period key and limits so Level 4/5/6 responses
	// carry full materiality visibility.
	periodKey, err := StandingAuthPeriodKey(grant.CumulativePeriod, resolvedAsOf)
	if err != nil {
		return zero, err
	}
	res.CumulativePeriodKey = periodKey
	if cls.ImpactRequired() {
		res.SingleOpLimit = cloneUSDPtr(classLimit.Single)
		res.CumulativePeriodLimit = cloneUSDPtr(classLimit.Cumulative)
	}

	// =========================================================================
	// LEVEL 4 (awaiting_evidence): Evidence & Completeness Preconditions
	// =========================================================================
	var level4 []string
	reqEv := grant.RequiredEvidence

	if reqEv.RequireSourceDocID {
		if canonReq.SourceDocID == "" {
			level4 = append(level4, StandingAuthReasonMissingSourceDocID)
		} else if _, _, docErr := readActiveDocumentRef(tx, canonReq.SourceDocID); docErr != nil {
			if errors.Is(docErr, ErrNotFound) {
				level4 = append(level4, StandingAuthReasonSourceDocNotFound)
			} else {
				return zero, docErr
			}
		}
	}

	if reqEv.RequireCompletenessCloseReady {
		if canonReq.CompletenessStatus == "" || !IsCompletenessStatusCloseReady(canonReq.CompletenessStatus) {
			level4 = append(level4, StandingAuthReasonCompletenessNotCloseReady)
		}
	}

	// Load supplied EvidenceRefs once for RequireVerifiedEvidenceRefs,
	// MinAuthorityRank, and RequiredSourceDomains checks.
	var loadedEvidence []EvidenceRef
	if len(canonReq.EvidenceRefIDs) > 0 &&
		(reqEv.RequireVerifiedEvidenceRefs || reqEv.MinAuthorityRank != nil || len(reqEv.RequiredSourceDomains) > 0) {
		loadedEvidence = make([]EvidenceRef, 0, len(canonReq.EvidenceRefIDs))
		for _, evID := range canonReq.EvidenceRefIDs {
			_, evEnv, evErr := readActiveEvidenceRefTx(tx, evID)
			if evErr != nil {
				if errors.Is(evErr, ErrNotFound) {
					if reqEv.RequireVerifiedEvidenceRefs {
						level4 = append(level4, StandingAuthReasonEvidenceRefNotVerified)
					}
					continue
				}
				return zero, evErr
			}
			loadedEvidence = append(loadedEvidence, evEnv.Payload)
		}
	}

	if reqEv.RequireVerifiedEvidenceRefs {
		if len(canonReq.EvidenceRefIDs) == 0 {
			level4 = append(level4, StandingAuthReasonMissingVerifiedEvidenceRefs)
		} else if len(loadedEvidence) != len(canonReq.EvidenceRefIDs) {
			level4 = append(level4, StandingAuthReasonEvidenceRefNotVerified)
		} else {
			for _, ev := range loadedEvidence {
				if ev.VerificationStatus != EvidenceVerificationVerified {
					level4 = append(level4, StandingAuthReasonEvidenceRefNotVerified)
					break
				}
			}
		}
	}

	if reqEv.MinAuthorityRank != nil {
		minRank := *reqEv.MinAuthorityRank
		rankOK := false
		if canonReq.SourceAuthorityRank != nil {
			rankOK = *canonReq.SourceAuthorityRank <= minRank
		} else if len(canonReq.EvidenceRefIDs) > 0 && len(loadedEvidence) == len(canonReq.EvidenceRefIDs) {
			allRankedAndSufficient := true
			for _, ev := range loadedEvidence {
				if ev.AuthorityRank == nil || *ev.AuthorityRank > minRank {
					allRankedAndSufficient = false
					break
				}
			}
			rankOK = allRankedAndSufficient
		}
		if !rankOK {
			level4 = append(level4, StandingAuthReasonInsufficientSourceAuthority)
		}
	}

	if len(reqEv.RequiredSourceDomains) > 0 {
		observedSourceDomains := make(map[DataSourceDomain]struct{})
		for _, dom := range effectiveDomains {
			d := DataSourceDomain(dom)
			if d.IsValid() {
				observedSourceDomains[d] = struct{}{}
			}
		}
		for _, ev := range loadedEvidence {
			if ev.DataSourceDomain.IsValid() {
				observedSourceDomains[ev.DataSourceDomain] = struct{}{}
			}
		}
		for _, reqDom := range reqEv.RequiredSourceDomains {
			if _, ok := observedSourceDomains[reqDom]; !ok {
				level4 = append(level4, StandingAuthReasonMissingRequiredSourceDomain)
				break
			}
		}
	}

	if len(level4) > 0 {
		res.Decision = StandingAuthDecisionAwaitingEvidence
		res.ReasonCodes = sortUniqueStrings(level4)
		return res, nil
	}

	// =========================================================================
	// LEVEL 5 (requires_explicit_approval): Per-Class Exact-Cent Materiality
	// & Isolated (grantId, operationClass, periodKey) Cumulative Carryover
	// =========================================================================
	priorBig, err := sumStandingAuthCumulativeUsageTx(tx, grant.ID, cls, periodKey, canonReq.IdempotencyKey)
	if err != nil {
		return zero, err
	}
	if priorBig.IsInt64() {
		res.PriorCumulativeUsed = USDFromCents(priorBig.Int64())
	}

	var level5 []string
	impactVal, impactKnown := res.SingleOpImpact.Value()

	if cls.ImpactRequired() {
		if !impactKnown {
			res.ProjectedCumulativeUsed = Balance{}
			level5 = append(level5, StandingAuthReasonMaterialityImpactUnknown)
		} else {
			absImpactCents := impactVal.Cents()
			projBig := new(big.Int).Add(priorBig, big.NewInt(absImpactCents))
			if projBig.IsInt64() {
				res.ProjectedCumulativeUsed = KnownBalance(USDFromCents(projBig.Int64()))
			} else {
				res.ProjectedCumulativeUsed = Balance{}
			}
			if classLimit.Single == nil || absImpactCents > classLimit.Single.Cents() {
				level5 = append(level5, StandingAuthReasonExceedsSingleOpMateriality)
			}
			if classLimit.Cumulative == nil || projBig.Cmp(big.NewInt(classLimit.Cumulative.Cents())) > 0 {
				level5 = append(level5, StandingAuthReasonExceedsCumulativeMateriality)
			}
		}
	} else {
		// Ungated classes preserve $0.00 impact; explicit unknown fails closed,
		// and any non-zero impact also fails closed.
		if !impactKnown {
			res.ProjectedCumulativeUsed = Balance{}
			level5 = append(level5, StandingAuthReasonMaterialityImpactUnknown)
		} else {
			absImpactCents := impactVal.Cents()
			projBig := new(big.Int).Add(priorBig, big.NewInt(absImpactCents))
			if projBig.IsInt64() {
				res.ProjectedCumulativeUsed = KnownBalance(USDFromCents(projBig.Int64()))
			} else {
				res.ProjectedCumulativeUsed = Balance{}
			}
			if absImpactCents != 0 {
				level5 = append(level5, StandingAuthReasonExceedsSingleOpMateriality)
			}
		}
	}

	if len(level5) > 0 {
		res.Decision = StandingAuthDecisionRequiresExplicitApproval
		res.ReasonCodes = sortUniqueStrings(level5)
		return res, nil
	}

	// =========================================================================
	// LEVEL 6 (authorized)
	// =========================================================================
	res.Decision = StandingAuthDecisionAuthorized
	res.ReasonCodes = []string{}
	return res, nil
}

// EvaluateAuthorization deterministically evaluates whether an actor and
// operation are authorized under persisted StandingAuthorization grants in a
// single consistent read-only snapshot (h.db.View), strictly enforcing all 6
// precedence levels (ADR-0007 INV-0007-02, INV-0007-04, INV-0007-08).
// When called on a host-scoped *Household bound via
// WithStandingAuthorizationScope, EvalInstant() is sampled exactly once at
// entry and conflicting caller asOf/asOfInstant or mismatched actorId fail
// closed at Level 1.
func (h *Household) EvaluateAuthorization(ctx context.Context, req EvaluateAuthorizationRequest) (EvaluateAuthorizationResult, error) {
	if err := req.Validate(); err != nil {
		return EvaluateAuthorizationResult{}, err
	}
	var (
		hasScope bool
		evalNow  time.Time
		scope    *StandingAuthorizationScope
	)
	if h.isStandingAuthScoped() {
		hasScope = true
		scope = h.standingAuthScope
		var err error
		evalNow, err = scope.sampleEvalInstant()
		if err != nil {
			return EvaluateAuthorizationResult{}, err
		}
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) (EvaluateAuthorizationResult, error) {
		var opts evaluateAuthorizationOptions
		if hasScope {
			clock, err := resolveStandingAuthClockTx(tx, evalNow)
			if err != nil {
				return EvaluateAuthorizationResult{}, err
			}
			opts = evaluateAuthorizationOptions{
				HostScoped:            true,
				HostActorID:           scope.ActorID,
				HostEvalDate:          clock.AuthEvalDate,
				HostReportingTimezone: clock.ReportingTimezone,
			}
		}
		return evaluateAuthorizationTx(tx, req, opts)
	})
}
