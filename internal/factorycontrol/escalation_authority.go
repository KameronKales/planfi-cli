package factorycontrol

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Schema and contract version constants for slice cap-1053:esc-authority-epochs-adjudication.
const (
	SchemaOperatorResumeCommandV1         = "operator-resume-command/v1"
	SchemaControllerObservationExportV1   = ControllerObservationExportSchemaV1
	SchemaFactoryAdjudicationV1           = FactoryAdjudicationSchemaV1
	SchemaAuthorityResetResultV1          = "factory-escalation-authority-reset/v1"
	SchemaAuthorityAdjudicationResultV1   = "factory-escalation-authority-adjudication/v1"
	AuthorityEvidenceDigestDomainPrefixV1 = "planfi-escalation-evidence/v1"
)

// Hold classifications for authority enforcement.
const (
	AuthorityHoldKindImplementationDefect = FailureClassImplementationDefect
	AuthorityHoldKindCIOrTestDefect       = FailureClassCIOrTestDefect
	AuthorityHoldKindReviewBounce         = "review_bounce"
	AuthorityHoldKindPRLessImplementation = "pr_less_implementation"
	AuthorityHoldKindFinancialAmbiguity   = FailureClassProductOrFinancialAmbiguity
	AuthorityHoldKindSecurityGate         = FailureClassSecurityOrIrreversibleGate
)

// Adjudication verdicts accepted under factory-adjudication/v1.
const (
	AdjudicationVerdictRemediate  = "REMEDIATE"
	AdjudicationVerdictReplanSpec = "REPLAN_SPEC"
	AdjudicationVerdictNeedsHuman = "NEEDS_HUMAN"
)

// Adjudication assignment lifecycle states in the controller registry.
const (
	AdjudicationAssignmentOpen       = "open"
	AdjudicationAssignmentConsumed   = "consumed"
	AdjudicationAssignmentSuperseded = "superseded"
	AdjudicationAssignmentExpired    = "expired"
)

// Authority routing actions aligned with factory-escalation/v1 action vocabulary.
const (
	AuthorityActionNone               = EscalationActionNone
	AuthorityActionHoldIncomplete     = EscalationActionHoldIncomplete
	AuthorityActionCorrectiveRetry    = EscalationActionCorrectiveRetry
	AuthorityActionReplanSpec         = EscalationActionReplanSpec
	AuthorityActionEscalateNeedsHuman = EscalationActionEscalateNeedsHuman
)

var (
	authorityFullSHARe         = regexp.MustCompile(`^[0-9a-fA-F]{40}$`)
	authoritySHA256HexRe       = regexp.MustCompile(`^[0-9a-fA-F]{64}$`)
	authorityPositiveIntRe     = regexp.MustCompile(`^[1-9][0-9]*$`)
	authorityNonNegativeIntRe  = regexp.MustCompile(`^(?:0|[1-9][0-9]*)$`)
	authorityHumanDecisionRe   = regexp.MustCompile(`(?im)^\s*#{1,6}\s+human\s+decision\b`)
	authorityHoldCommandRe     = regexp.MustCompile(`(?i)^(?:/hold\b|hold\b)`)
	authorityAdjudicationEnvRe = regexp.MustCompile(`(?s)^<!--\s*planfi-adjudication\s*:\s*(\{.*\})\s*-->$`)
)

// OperatorResumeParseError describes why a comment body was rejected as a
// standalone operator-resume-command/v1 command.
type OperatorResumeParseError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e *OperatorResumeParseError) Error() string {
	return fmt.Sprintf("%s: %s", e.Code, e.Message)
}

// OperatorResumeCommand is the parsed representation of an operator-facing
// `/resume` command (`operator-resume-command/v1`).
type OperatorResumeCommand struct {
	Schema     string `json:"schema"`
	Issue      int    `json:"issue"`
	PR         *int   `json:"pr"`
	PRLess     bool   `json:"pr_less"`
	Epoch      *int   `json:"epoch,omitempty"`
	HeadSHA    string `json:"head_sha,omitempty"`
	RawCommand string `json:"raw_command"`
}

// ParseOperatorResumeCommand parses a strictly standalone single-line operator
// command:
//   - `/resume issue=N pr=M epoch=E head=FULL_SHA`
//   - `/resume issue=N pr=none head=none` (with optional `epoch=E`)
//
// Hold text, free-form `## Human decision` headings, multi-line prose, quoted
// commands, fenced examples, short SHA prefixes, unknown/duplicate keys, and
// mismatched `pr=none`/`head=none` combinations are strictly rejected.
func ParseOperatorResumeCommand(body string) (OperatorResumeCommand, error) {
	normalized := strings.ReplaceAll(body, "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "\n")
	trimmed := strings.TrimSpace(normalized)
	if trimmed == "" {
		return OperatorResumeCommand{}, &OperatorResumeParseError{
			Code:    "empty_command",
			Message: "comment body is empty",
		}
	}
	if authorityHumanDecisionRe.MatchString(trimmed) {
		return OperatorResumeCommand{}, &OperatorResumeParseError{
			Code:    "free_form_human_decision_rejected",
			Message: "free-form Human decision headings cannot reset an escalation epoch; use a standalone /resume command",
		}
	}
	if strings.Contains(trimmed, "\n") {
		if authorityHoldCommandRe.MatchString(trimmed) {
			return OperatorResumeCommand{}, &OperatorResumeParseError{
				Code:    "hold_text_rejected",
				Message: "hold instructions cannot reset an escalation epoch",
			}
		}
		return OperatorResumeCommand{}, &OperatorResumeParseError{
			Code:    "non_standalone_command",
			Message: "operator /resume command must be a single standalone line with no surrounding prose or headings",
		}
	}
	if authorityHoldCommandRe.MatchString(trimmed) {
		return OperatorResumeCommand{}, &OperatorResumeParseError{
			Code:    "hold_text_rejected",
			Message: "hold instructions cannot reset an escalation epoch",
		}
	}
	if strings.HasPrefix(trimmed, ">") || strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "`") {
		return OperatorResumeCommand{}, &OperatorResumeParseError{
			Code:    "non_standalone_command",
			Message: "quoted or fenced /resume text is not a standalone command",
		}
	}

	fields := strings.Fields(trimmed)
	if len(fields) == 0 || fields[0] != "/resume" {
		return OperatorResumeCommand{}, &OperatorResumeParseError{
			Code:    "not_a_resume_command",
			Message: "standalone line does not begin with /resume",
		}
	}

	kv := make(map[string]string, 4)
	for _, tok := range fields[1:] {
		eq := strings.IndexByte(tok, '=')
		if eq <= 0 || eq == len(tok)-1 {
			return OperatorResumeCommand{}, &OperatorResumeParseError{
				Code:    "invalid_command_syntax",
				Message: fmt.Sprintf("expected key=value token, got %q", tok),
			}
		}
		key := tok[:eq]
		val := tok[eq+1:]
		switch key {
		case "issue", "pr", "epoch", "head":
		default:
			return OperatorResumeCommand{}, &OperatorResumeParseError{
				Code:    "unknown_command_key",
				Message: fmt.Sprintf("unexpected /resume key %q", key),
			}
		}
		if _, dup := kv[key]; dup {
			return OperatorResumeCommand{}, &OperatorResumeParseError{
				Code:    "duplicate_command_key",
				Message: fmt.Sprintf("duplicate /resume key %q", key),
			}
		}
		kv[key] = val
	}

	issueRaw, ok := kv["issue"]
	if !ok {
		return OperatorResumeCommand{}, &OperatorResumeParseError{
			Code:    "missing_required_field",
			Message: "missing required issue=N parameter",
		}
	}
	if !authorityPositiveIntRe.MatchString(issueRaw) {
		return OperatorResumeCommand{}, &OperatorResumeParseError{
			Code:    "invalid_issue_number",
			Message: fmt.Sprintf("invalid issue number %q", issueRaw),
		}
	}
	issueNum, err := strconv.Atoi(issueRaw)
	if err != nil || issueNum <= 0 {
		return OperatorResumeCommand{}, &OperatorResumeParseError{
			Code:    "invalid_issue_number",
			Message: fmt.Sprintf("invalid issue number %q", issueRaw),
		}
	}

	prRaw, ok := kv["pr"]
	if !ok {
		return OperatorResumeCommand{}, &OperatorResumeParseError{
			Code:    "missing_required_field",
			Message: "missing required pr=M or pr=none parameter",
		}
	}
	headRaw, ok := kv["head"]
	if !ok {
		return OperatorResumeCommand{}, &OperatorResumeParseError{
			Code:    "missing_required_field",
			Message: "missing required head=FULL_SHA or head=none parameter",
		}
	}

	cmd := OperatorResumeCommand{
		Schema:     SchemaOperatorResumeCommandV1,
		Issue:      issueNum,
		RawCommand: trimmed,
	}

	if prRaw == "none" || headRaw == "none" {
		if prRaw != "none" || headRaw != "none" {
			return OperatorResumeCommand{}, &OperatorResumeParseError{
				Code:    "mismatched_pr_none_head",
				Message: "pr=none and head=none must be specified together for a PR-less implementation hold",
			}
		}
		cmd.PRLess = true
		cmd.PR = nil
		cmd.HeadSHA = ""
	} else {
		if !authorityPositiveIntRe.MatchString(prRaw) {
			return OperatorResumeCommand{}, &OperatorResumeParseError{
				Code:    "invalid_pr_target",
				Message: fmt.Sprintf("invalid pr target %q", prRaw),
			}
		}
		prNum, err := strconv.Atoi(prRaw)
		if err != nil || prNum <= 0 {
			return OperatorResumeCommand{}, &OperatorResumeParseError{
				Code:    "invalid_pr_target",
				Message: fmt.Sprintf("invalid pr target %q", prRaw),
			}
		}
		if !authorityFullSHARe.MatchString(headRaw) {
			return OperatorResumeCommand{}, &OperatorResumeParseError{
				Code:    "invalid_head_sha",
				Message: fmt.Sprintf("head must be an exact 40-character hexadecimal SHA, got %q", headRaw),
			}
		}
		cmd.PR = &prNum
		cmd.HeadSHA = strings.ToLower(headRaw)
	}

	epochRaw, hasEpoch := kv["epoch"]
	if !hasEpoch {
		if !cmd.PRLess {
			return OperatorResumeCommand{}, &OperatorResumeParseError{
				Code:    "missing_required_field",
				Message: "missing required epoch=E parameter for PR-targeted /resume",
			}
		}
	} else {
		if !authorityNonNegativeIntRe.MatchString(epochRaw) {
			return OperatorResumeCommand{}, &OperatorResumeParseError{
				Code:    "invalid_epoch",
				Message: fmt.Sprintf("invalid epoch %q", epochRaw),
			}
		}
		epochNum, err := strconv.Atoi(epochRaw)
		if err != nil || epochNum < 0 {
			return OperatorResumeCommand{}, &OperatorResumeParseError{
				Code:    "invalid_epoch",
				Message: fmt.Sprintf("invalid epoch %q", epochRaw),
			}
		}
		cmd.Epoch = &epochNum
	}

	return cmd, nil
}

// FormatOperatorResumeCommand returns the canonical standalone command spelling.
func FormatOperatorResumeCommand(cmd OperatorResumeCommand) string {
	if cmd.PRLess {
		if cmd.Epoch != nil {
			return fmt.Sprintf("/resume issue=%d pr=none epoch=%d head=none", cmd.Issue, *cmd.Epoch)
		}
		return fmt.Sprintf("/resume issue=%d pr=none head=none", cmd.Issue)
	}
	pr := 0
	if cmd.PR != nil {
		pr = *cmd.PR
	}
	epoch := 0
	if cmd.Epoch != nil {
		epoch = *cmd.Epoch
	}
	return fmt.Sprintf("/resume issue=%d pr=%d epoch=%d head=%s", cmd.Issue, pr, epoch, strings.ToLower(cmd.HeadSHA))
}

// AuthorityCIAttempt uniquely identifies one completed CI workflow run attempt.
type AuthorityCIAttempt struct {
	WorkflowRunID int64 `json:"workflow_run_id"`
	RunAttempt    int   `json:"run_attempt"`
}

// AuthorityActorPermission records controller-authenticated actor identity and
// explicit authority grants from the trusted controller observation export.
type AuthorityActorPermission struct {
	ActorID                 string `json:"actor_id"`
	Login                   string `json:"login"`
	Association             string `json:"association"`
	CanResumeRetry          bool   `json:"can_resume_retry"`
	CanResolveFinancialHold bool   `json:"can_resolve_financial_hold,omitempty"`
	CanResolveSecurityHold  bool   `json:"can_resolve_security_hold,omitempty"`
}

// AuthorityObservationExport is the trusted controller export carrying
// authenticated actor permissions, durable receipt completeness, and
// adjudication registry assignments (`controller-observation-export/v1`).
type AuthorityObservationExport struct {
	Schema                  string                            `json:"schema"`
	Repository              string                            `json:"repository,omitempty"`
	ObservedAt              *time.Time                        `json:"observed_at,omitempty"`
	Complete                bool                              `json:"complete"`
	ReceiptHistoryComplete  bool                              `json:"receipt_history_complete"`
	TimelineComplete        bool                              `json:"timeline_complete"`
	AssignmentsComplete     bool                              `json:"assignments_complete,omitempty"`
	MissingEvidence         []string                          `json:"missing_evidence,omitempty"`
	AuthorizedActors        []AuthorityActorPermission        `json:"authorized_actors,omitempty"`
	AdjudicationAssignments []AuthorityAdjudicationAssignment `json:"adjudication_assignments,omitempty"`
	ConsumedSubmissionIDs   []string                          `json:"consumed_submission_ids,omitempty"`
}

// AuthorityCommentObservation carries controller-authenticated GitHub comment
// metadata for an operator decision candidate.
type AuthorityCommentObservation struct {
	CommentID         int64      `json:"comment_id"`
	Repository        string     `json:"repository,omitempty"`
	Issue             int        `json:"issue"`
	ActorID           string     `json:"actor_id,omitempty"`
	Author            string     `json:"author,omitempty"`
	AuthorAssociation string     `json:"author_association,omitempty"`
	Body              string     `json:"body"`
	CreatedAt         time.Time  `json:"created_at"`
	UpdatedAt         *time.Time `json:"updated_at,omitempty"`
	Edited            bool       `json:"edited,omitempty"`
	Authenticated     bool       `json:"authenticated"`
}

// AuthorityLabelEvent records an observed GitHub label transition (such as
// `needs-human` removal), which requests reconciliation but cannot alone reset
// an escalation epoch.
type AuthorityLabelEvent struct {
	Event            string    `json:"event"`
	Label            string    `json:"label"`
	Actor            string    `json:"actor,omitempty"`
	ActorAssociation string    `json:"actor_association,omitempty"`
	CreatedAt        time.Time `json:"created_at"`
}

// AuthorityEpochHistoryEntry is an immutable audit record of one applied
// compare-and-set epoch transition.
type AuthorityEpochHistoryEntry struct {
	FromEpoch              int                  `json:"from_epoch"`
	ToEpoch                int                  `json:"to_epoch"`
	CommentID              int64                `json:"comment_id"`
	ActorID                string               `json:"actor_id"`
	Author                 string               `json:"author"`
	AuthorAssociation      string               `json:"author_association"`
	SourceTime             time.Time            `json:"source_time"`
	ExpectedHeadSHA        string               `json:"expected_head_sha,omitempty"`
	PRLess                 bool                 `json:"pr_less,omitempty"`
	HoldKindResolved       string               `json:"hold_kind_resolved,omitempty"`
	HoldIDResolved         string               `json:"hold_id_resolved,omitempty"`
	HoldStartedAt          *time.Time           `json:"hold_started_at,omitempty"`
	AcknowledgedReviewIDs  []int64              `json:"acknowledged_review_ids"`
	AcknowledgedCIAttempts []AuthorityCIAttempt `json:"acknowledged_ci_attempts"`
}

// AuthorityEpochTargetState captures the durable epoch and hold state for one
// scoped target `(repository, issue, pr)` or PR-less hold `(repository, issue, nil)`.
type AuthorityEpochTargetState struct {
	Repository               string                       `json:"repository"`
	Issue                    int                          `json:"issue"`
	PR                       *int                         `json:"pr"`
	PRLess                   bool                         `json:"pr_less,omitempty"`
	ProvablyPRLess           *bool                        `json:"provably_pr_less,omitempty"`
	OpenPRNumbers            []int                        `json:"open_pr_numbers,omitempty"`
	EpochKnown               bool                         `json:"epoch_known"`
	Epoch                    int                          `json:"epoch"`
	EpochStartedAt           *time.Time                   `json:"epoch_started_at,omitempty"`
	ActiveHold               bool                         `json:"active_hold"`
	HoldKind                 string                       `json:"hold_kind,omitempty"`
	ActiveHoldID             string                       `json:"active_hold_id,omitempty"`
	ActiveHoldStartedAt      *time.Time                   `json:"active_hold_started_at,omitempty"`
	CurrentHeadSHA           string                       `json:"current_head_sha,omitempty"`
	PendingReviews           []AuthorityReviewEvidence    `json:"pending_reviews,omitempty"`
	PendingCIAttemptEvidence []AuthorityCIAttemptEvidence `json:"pending_ci_attempt_evidence,omitempty"`
	PendingReviewIDs         []int64                      `json:"pending_review_ids,omitempty"`
	PendingCIAttempts        []AuthorityCIAttempt         `json:"pending_ci_attempts,omitempty"`
	AcknowledgedReviewIDs    []int64                      `json:"acknowledged_review_ids"`
	AcknowledgedCIAttempts   []AuthorityCIAttempt         `json:"acknowledged_ci_attempts"`
	AppliedCommentIDs        []int64                      `json:"applied_comment_ids"`
	History                  []AuthorityEpochHistoryEntry `json:"history"`
}

// AuthorityResetReceipt records one durably applied compare-and-set epoch reset.
type AuthorityResetReceipt struct {
	Repository             string               `json:"repository"`
	Issue                  int                  `json:"issue"`
	PR                     *int                 `json:"pr"`
	PRLess                 bool                 `json:"pr_less,omitempty"`
	FromEpoch              int                  `json:"from_epoch"`
	ToEpoch                int                  `json:"to_epoch"`
	CommentID              int64                `json:"comment_id"`
	ActorID                string               `json:"actor_id"`
	Author                 string               `json:"author"`
	AuthorAssociation      string               `json:"author_association"`
	SourceTime             time.Time            `json:"source_time"`
	ExpectedHeadSHA        string               `json:"expected_head_sha,omitempty"`
	HoldIDResolved         string               `json:"hold_id_resolved,omitempty"`
	HoldStartedAt          *time.Time           `json:"hold_started_at,omitempty"`
	AcknowledgedReviewIDs  []int64              `json:"acknowledged_review_ids"`
	AcknowledgedCIAttempts []AuthorityCIAttempt `json:"acknowledged_ci_attempts"`
}

// AuthorityRejectedCommand records a candidate comment that produced zero reset.
type AuthorityRejectedCommand struct {
	CommentID  int64  `json:"comment_id"`
	Author     string `json:"author,omitempty"`
	ReasonCode string `json:"reason_code"`
	Detail     string `json:"detail"`
}

// AuthorityResetInput is the deterministic input to ResolveHumanRetryReset.
type AuthorityResetInput struct {
	Repository      string                        `json:"repository"`
	Issue           int                           `json:"issue"`
	Targets         []AuthorityEpochTargetState   `json:"targets"`
	Comments        []AuthorityCommentObservation `json:"comments,omitempty"`
	UnlabelEvents   []AuthorityLabelEvent         `json:"unlabel_events,omitempty"`
	AppliedReceipts []AuthorityResetReceipt       `json:"applied_receipts,omitempty"`
	Export          *AuthorityObservationExport   `json:"export"`
}

// AuthorityResetResult is the deterministic output of ResolveHumanRetryReset.
type AuthorityResetResult struct {
	Schema             string                      `json:"schema"`
	Repository         string                      `json:"repository"`
	Issue              int                         `json:"issue"`
	EvidenceStatus     string                      `json:"evidence_status"`
	RoutingAction      string                      `json:"routing_action"`
	ReasonCode         string                      `json:"reason_code"`
	MissingEvidence    []string                    `json:"missing_evidence,omitempty"`
	ResetCount         int                         `json:"reset_count"`
	AppliedResets      []AuthorityResetReceipt     `json:"applied_resets"`
	RejectedCommands   []AuthorityRejectedCommand  `json:"rejected_commands,omitempty"`
	UnlabelOnlyIgnored bool                        `json:"unlabel_only_ignored,omitempty"`
	ReviewWaived       bool                        `json:"review_waived"`
	Targets            []AuthorityEpochTargetState `json:"targets"`
}

// ResolveHumanRetryReset evaluates authenticated operator comments, durable
// reset receipts, and label-removal notifications against target hold states
// using compare-and-set on (repository, issue, pr, old_epoch) with immutable
// comment-ID deduplication.
//
// It is pure and never mutates its input slices or pointers.
func ResolveHumanRetryReset(in AuthorityResetInput) AuthorityResetResult {
	res := AuthorityResetResult{
		Schema:         SchemaAuthorityResetResultV1,
		Repository:     strings.TrimSpace(in.Repository),
		Issue:          in.Issue,
		EvidenceStatus: EvidenceStatusComplete,
		RoutingAction:  AuthorityActionNone,
		ReasonCode:     "no_reset_applied",
		AppliedResets:  []AuthorityResetReceipt{},
		ReviewWaived:   false,
		Targets:        cloneAuthorityTargets(in.Targets),
	}

	failIncomplete := func(missingCodes ...string) AuthorityResetResult {
		res.EvidenceStatus = EvidenceStatusIndeterminate
		res.RoutingAction = AuthorityActionHoldIncomplete
		res.ReasonCode = "incomplete_reset_evidence"
		res.MissingEvidence = dedupeSortStrings(append(res.MissingEvidence, missingCodes...))
		res.ResetCount = 0
		res.AppliedResets = []AuthorityResetReceipt{}
		res.Targets = cloneAuthorityTargets(in.Targets)
		sortAuthorityTargets(res.Targets)
		return res
	}

	// 1. Validate export completeness and schema fail-closed.
	missing := collectResetMissingEvidence(in)
	if len(missing) > 0 {
		return failIncomplete(missing...)
	}

	// 2. Scope and validate durable receipts before incorporating any IDs.
	appliedCommentIDsByTarget := make(map[string]map[int64]bool)
	recordAppliedComment := func(key string, cid int64) {
		if cid <= 0 {
			return
		}
		if appliedCommentIDsByTarget[key] == nil {
			appliedCommentIDsByTarget[key] = make(map[int64]bool)
		}
		appliedCommentIDsByTarget[key][cid] = true
	}
	isAppliedComment := func(key string, cid int64) bool {
		return appliedCommentIDsByTarget[key][cid]
	}

	for i := range res.Targets {
		t := &res.Targets[i]
		if !strings.EqualFold(strings.TrimSpace(t.Repository), strings.TrimSpace(in.Repository)) || t.Issue != in.Issue {
			continue
		}
		key := authorityTargetKey(t.Repository, t.Issue, t.PR, t.PRLess)
		for _, cid := range t.AppliedCommentIDs {
			recordAppliedComment(key, cid)
		}
		for _, h := range t.History {
			recordAppliedComment(key, h.CommentID)
		}
	}

	seenReceiptsByTargetEpoch := make(map[string]map[int]AuthorityResetReceipt)
	seenReceiptsByTargetComment := make(map[string]map[int64]AuthorityResetReceipt)
	for _, rcpt := range in.AppliedReceipts {
		if strings.TrimSpace(rcpt.Repository) == "" || rcpt.Issue <= 0 {
			return failIncomplete("incomplete_reset_receipt")
		}
		if (rcpt.PRLess && rcpt.PR != nil) || (!rcpt.PRLess && (rcpt.PR == nil || *rcpt.PR <= 0)) {
			return failIncomplete("incomplete_reset_receipt")
		}
		// Ignore receipts scoped to a different repository or issue so foreign
		// receipts can never pollute deduplication, evidence, or epoch checks.
		if !strings.EqualFold(strings.TrimSpace(rcpt.Repository), strings.TrimSpace(in.Repository)) || rcpt.Issue != in.Issue {
			continue
		}
		if rcpt.CommentID <= 0 || rcpt.SourceTime.IsZero() {
			return failIncomplete("incomplete_reset_receipt")
		}
		if rcpt.FromEpoch < 0 || rcpt.ToEpoch != rcpt.FromEpoch+1 {
			return failIncomplete("durable_epoch_state_inconsistent")
		}
		target := findAuthorityTarget(res.Targets, rcpt.Repository, rcpt.Issue, rcpt.PR, rcpt.PRLess)
		if target == nil {
			continue
		}
		if rcpt.ToEpoch > target.Epoch {
			return failIncomplete("durable_epoch_state_inconsistent")
		}
		if rcpt.ToEpoch == target.Epoch && target.EpochStartedAt != nil && !target.EpochStartedAt.IsZero() &&
			!rcpt.SourceTime.Equal(*target.EpochStartedAt) {
			return failIncomplete("durable_epoch_state_inconsistent")
		}
		for _, h := range target.History {
			if h.ToEpoch == rcpt.ToEpoch && (h.FromEpoch != rcpt.FromEpoch || h.CommentID != rcpt.CommentID) {
				return failIncomplete("durable_epoch_state_inconsistent")
			}
			if h.CommentID == rcpt.CommentID && (h.FromEpoch != rcpt.FromEpoch || h.ToEpoch != rcpt.ToEpoch) {
				return failIncomplete("durable_epoch_state_inconsistent")
			}
		}
		key := authorityTargetKey(target.Repository, target.Issue, target.PR, target.PRLess)
		if seenReceiptsByTargetEpoch[key] == nil {
			seenReceiptsByTargetEpoch[key] = make(map[int]AuthorityResetReceipt)
		}
		if prev, ok := seenReceiptsByTargetEpoch[key][rcpt.ToEpoch]; ok &&
			(prev.FromEpoch != rcpt.FromEpoch || prev.CommentID != rcpt.CommentID || !prev.SourceTime.Equal(rcpt.SourceTime)) {
			return failIncomplete("durable_epoch_state_inconsistent")
		}
		seenReceiptsByTargetEpoch[key][rcpt.ToEpoch] = rcpt
		if seenReceiptsByTargetComment[key] == nil {
			seenReceiptsByTargetComment[key] = make(map[int64]AuthorityResetReceipt)
		}
		if prev, ok := seenReceiptsByTargetComment[key][rcpt.CommentID]; ok &&
			(prev.FromEpoch != rcpt.FromEpoch || prev.ToEpoch != rcpt.ToEpoch) {
			return failIncomplete("durable_epoch_state_inconsistent")
		}
		seenReceiptsByTargetComment[key][rcpt.CommentID] = rcpt

		recordAppliedComment(key, rcpt.CommentID)
		target.AppliedCommentIDs = appendMissingInt64(target.AppliedCommentIDs, rcpt.CommentID)
		target.AcknowledgedReviewIDs = appendMissingInt64(target.AcknowledgedReviewIDs, rcpt.AcknowledgedReviewIDs...)
		target.AcknowledgedCIAttempts = appendMissingCIAttempts(target.AcknowledgedCIAttempts, rcpt.AcknowledgedCIAttempts...)
	}

	// 3. Process comments in deterministic canonical order (CreatedAt, CommentID).
	// Unlabel events request reconciliation only; arrival order relative to
	// comments has zero effect on epoch transitions.
	comments := append([]AuthorityCommentObservation(nil), in.Comments...)
	sort.Slice(comments, func(i, j int) bool {
		if !comments[i].CreatedAt.Equal(comments[j].CreatedAt) {
			return comments[i].CreatedAt.Before(comments[j].CreatedAt)
		}
		return comments[i].CommentID < comments[j].CommentID
	})

	for _, c := range comments {
		cmd, parseErr := ParseOperatorResumeCommand(c.Body)
		if parseErr != nil {
			code := "invalid_command_syntax"
			if pe, ok := parseErr.(*OperatorResumeParseError); ok {
				code = pe.Code
			}
			res.RejectedCommands = append(res.RejectedCommands, AuthorityRejectedCommand{
				CommentID:  c.CommentID,
				Author:     c.Author,
				ReasonCode: code,
				Detail:     parseErr.Error(),
			})
			continue
		}

		// A parsed /resume command missing immutable comment ID or source time
		// cannot be safely deduplicated or watermarked -> hold_incomplete.
		if c.CommentID <= 0 || c.CreatedAt.IsZero() {
			return failIncomplete("comment_id_or_timestamp")
		}

		// Target-scoped comment-ID deduplication (replay / restart / duplicate webhook).
		cmdRepo := strings.TrimSpace(c.Repository)
		if cmdRepo == "" {
			cmdRepo = strings.TrimSpace(in.Repository)
		}
		cmdKey := authorityTargetKey(cmdRepo, cmd.Issue, cmd.PR, cmd.PRLess)
		if isAppliedComment(cmdKey, c.CommentID) {
			res.RejectedCommands = append(res.RejectedCommands, AuthorityRejectedCommand{
				CommentID:  c.CommentID,
				Author:     c.Author,
				ReasonCode: "duplicate_comment_id_replayed",
				Detail:     fmt.Sprintf("comment %d was already applied; replay produces zero additional reset", c.CommentID),
			})
			continue
		}

		// Edited comments are strictly rejected.
		if c.Edited || (c.UpdatedAt != nil && c.UpdatedAt.After(c.CreatedAt)) {
			res.RejectedCommands = append(res.RejectedCommands, AuthorityRejectedCommand{
				CommentID:  c.CommentID,
				Author:     c.Author,
				ReasonCode: "edited_command_rejected",
				Detail:     fmt.Sprintf("comment %d was edited after creation and cannot authorize an epoch reset", c.CommentID),
			})
			continue
		}

		// Resolve authenticated actor identity & retry permission strictly from
		// the trusted controller observation export (never unauthenticated text).
		if !c.Authenticated {
			res.RejectedCommands = append(res.RejectedCommands, AuthorityRejectedCommand{
				CommentID:  c.CommentID,
				Author:     c.Author,
				ReasonCode: "unauthenticated_comment_rejected",
				Detail:     "comment is not controller-authenticated",
			})
			continue
		}
		actor, authorized := resolveAuthorizedActor(in.Export, c)
		if !authorized || !actor.CanResumeRetry {
			res.RejectedCommands = append(res.RejectedCommands, AuthorityRejectedCommand{
				CommentID:  c.CommentID,
				Author:     c.Author,
				ReasonCode: "untrusted_or_unauthorized_actor",
				Detail:     fmt.Sprintf("actor %q is not authorized to reset escalation epochs", firstNonEmptyString(c.ActorID, c.Author)),
			})
			continue
		}

		// Repository and issue scoping.
		if strings.TrimSpace(c.Repository) != "" && !strings.EqualFold(strings.TrimSpace(c.Repository), strings.TrimSpace(in.Repository)) {
			res.RejectedCommands = append(res.RejectedCommands, AuthorityRejectedCommand{
				CommentID:  c.CommentID,
				Author:     actor.Login,
				ReasonCode: "repository_mismatch",
				Detail:     fmt.Sprintf("comment repository %q does not match %q", c.Repository, in.Repository),
			})
			continue
		}
		if c.Issue != in.Issue || cmd.Issue != in.Issue {
			res.RejectedCommands = append(res.RejectedCommands, AuthorityRejectedCommand{
				CommentID:  c.CommentID,
				Author:     actor.Login,
				ReasonCode: "issue_mismatch",
				Detail:     fmt.Sprintf("command issue=%d on comment issue=%d does not match target issue %d", cmd.Issue, c.Issue, in.Issue),
			})
			continue
		}

		// Locate exact scoped target.
		target := findAuthorityTarget(res.Targets, in.Repository, in.Issue, cmd.PR, cmd.PRLess)
		if cmd.PRLess {
			if target == nil {
				res.RejectedCommands = append(res.RejectedCommands, AuthorityRejectedCommand{
					CommentID:  c.CommentID,
					Author:     actor.Login,
					ReasonCode: "pr_less_target_not_found",
					Detail:     "no PR-less implementation hold exists for this issue",
				})
				continue
			}
			if target.ProvablyPRLess == nil {
				return failIncomplete("pr_less_proof")
			}
			if !*target.ProvablyPRLess || len(target.OpenPRNumbers) > 0 || hasAnyOpenPRTarget(res.Targets, in.Repository, in.Issue) {
				res.RejectedCommands = append(res.RejectedCommands, AuthorityRejectedCommand{
					CommentID:  c.CommentID,
					Author:     actor.Login,
					ReasonCode: "pr_less_target_rejected_open_pr_exists",
					Detail:     "pr=none head=none is only valid for a provably PR-less implementation hold",
				})
				continue
			}
		} else if target == nil {
			res.RejectedCommands = append(res.RejectedCommands, AuthorityRejectedCommand{
				CommentID:  c.CommentID,
				Author:     actor.Login,
				ReasonCode: "target_pr_not_found",
				Detail:     fmt.Sprintf("target PR #%d not found for issue %d", *cmd.PR, in.Issue),
			})
			continue
		}

		if !target.ActiveHold {
			res.RejectedCommands = append(res.RejectedCommands, AuthorityRejectedCommand{
				CommentID:  c.CommentID,
				Author:     actor.Login,
				ReasonCode: "no_active_hold",
				Detail:     "addressed target is not in an active hold",
			})
			continue
		}

		// Require authenticated hold kind before evaluating hold authority.
		holdKind := strings.TrimSpace(target.HoldKind)
		if holdKind == "" {
			return failIncomplete("active_hold_kind")
		}

		// PR-less /resume pr=none head=none applies exclusively to PR-less
		// implementation holds.
		if cmd.PRLess && !isPRLessImplementationHoldKind(holdKind) {
			res.RejectedCommands = append(res.RejectedCommands, AuthorityRejectedCommand{
				CommentID:  c.CommentID,
				Author:     actor.Login,
				ReasonCode: "pr_less_non_implementation_hold",
				Detail:     fmt.Sprintf("pr=none head=none cannot resolve non-implementation hold kind %q", holdKind),
			})
			continue
		}

		// Enforce governing human authority for persistent financial/security holds.
		if holdKind == AuthorityHoldKindFinancialAmbiguity && !actor.CanResolveFinancialHold {
			res.RejectedCommands = append(res.RejectedCommands, AuthorityRejectedCommand{
				CommentID:  c.CommentID,
				Author:     actor.Login,
				ReasonCode: "insufficient_financial_hold_authority",
				Detail:     "actor lacks governing human authority to resolve a persistent financial hold",
			})
			continue
		}
		if holdKind == AuthorityHoldKindSecurityGate && !actor.CanResolveSecurityHold {
			res.RejectedCommands = append(res.RejectedCommands, AuthorityRejectedCommand{
				CommentID:  c.CommentID,
				Author:     actor.Login,
				ReasonCode: "insufficient_security_hold_authority",
				Detail:     "actor lacks governing human authority to resolve a persistent security hold",
			})
			continue
		}

		// Verify exact head SHA and compare-and-set epoch.
		if !cmd.PRLess {
			targetHead := strings.ToLower(strings.TrimSpace(target.CurrentHeadSHA))
			if !authorityFullSHARe.MatchString(targetHead) {
				return failIncomplete("target_head_sha")
			}
			if cmd.HeadSHA != targetHead {
				res.RejectedCommands = append(res.RejectedCommands, AuthorityRejectedCommand{
					CommentID:  c.CommentID,
					Author:     actor.Login,
					ReasonCode: "head_sha_mismatch",
					Detail:     fmt.Sprintf("command head %s does not match active target head %s", cmd.HeadSHA, targetHead),
				})
				continue
			}
			if cmd.Epoch == nil || *cmd.Epoch != target.Epoch {
				got := -1
				if cmd.Epoch != nil {
					got = *cmd.Epoch
				}
				res.RejectedCommands = append(res.RejectedCommands, AuthorityRejectedCommand{
					CommentID:  c.CommentID,
					Author:     actor.Login,
					ReasonCode: "cas_epoch_mismatch",
					Detail:     fmt.Sprintf("compare-and-set failed: expected epoch %d, current epoch is %d", got, target.Epoch),
				})
				continue
			}
		} else if cmd.Epoch != nil && *cmd.Epoch != target.Epoch {
			res.RejectedCommands = append(res.RejectedCommands, AuthorityRejectedCommand{
				CommentID:  c.CommentID,
				Author:     actor.Login,
				ReasonCode: "cas_epoch_mismatch",
				Detail:     fmt.Sprintf("compare-and-set failed: expected epoch %d, current epoch is %d", *cmd.Epoch, target.Epoch),
			})
			continue
		}

		// Require authenticated evidence establishing the active hold interval
		// and tie the comment's source time strictly to this hold instance so
		// delayed comments from an earlier hold cannot clear a later hold or
		// move the epoch watermark backwards.
		if target.ActiveHoldStartedAt == nil || target.ActiveHoldStartedAt.IsZero() {
			return failIncomplete("active_hold_interval")
		}
		holdStartedAt := target.ActiveHoldStartedAt.UTC()
		if target.Epoch > 0 {
			if target.EpochStartedAt == nil || target.EpochStartedAt.IsZero() {
				return failIncomplete("epoch_started_at_watermark")
			}
			if holdStartedAt.Before(target.EpochStartedAt.UTC()) {
				return failIncomplete("active_hold_interval")
			}
		}
		if in.Export.ObservedAt != nil && !in.Export.ObservedAt.IsZero() && holdStartedAt.After(in.Export.ObservedAt.UTC()) {
			return failIncomplete("active_hold_interval")
		}

		srcTime := c.CreatedAt.UTC()
		if srcTime.Before(holdStartedAt) {
			res.RejectedCommands = append(res.RejectedCommands, AuthorityRejectedCommand{
				CommentID:  c.CommentID,
				Author:     actor.Login,
				ReasonCode: "command_predates_active_hold",
				Detail:     fmt.Sprintf("comment timestamp %s predates active hold start %s", srcTime.Format(time.RFC3339), holdStartedAt.Format(time.RFC3339)),
			})
			continue
		}
		if target.EpochStartedAt != nil && !target.EpochStartedAt.IsZero() && !srcTime.After(target.EpochStartedAt.UTC()) {
			res.RejectedCommands = append(res.RejectedCommands, AuthorityRejectedCommand{
				CommentID:  c.CommentID,
				Author:     actor.Login,
				ReasonCode: "command_predates_current_epoch",
				Detail:     fmt.Sprintf("comment timestamp %s does not advance past current epoch start %s", srcTime.Format(time.RFC3339), target.EpochStartedAt.UTC().Format(time.RFC3339)),
			})
			continue
		}

		// Bind the acknowledged review and CI attempt sets strictly to the
		// decision's source time and retain any evidence that arrived later.
		part, missingPending := partitionPendingEvidenceAtDecisionTime(target, srcTime)
		if len(missingPending) > 0 {
			return failIncomplete(missingPending...)
		}

		// Apply compare-and-set on (repository, issue, pr, old_epoch) once.
		oldEpoch := target.Epoch
		newEpoch := oldEpoch + 1
		ackReviews := part.ackReviews
		ackCI := part.ackCI
		expectedHead := ""
		if !cmd.PRLess {
			expectedHead = cmd.HeadSHA
		}
		holdID := strings.TrimSpace(target.ActiveHoldID)
		holdStartCopy := holdStartedAt

		entry := AuthorityEpochHistoryEntry{
			FromEpoch:              oldEpoch,
			ToEpoch:                newEpoch,
			CommentID:              c.CommentID,
			ActorID:                actor.ActorID,
			Author:                 actor.Login,
			AuthorAssociation:      strings.ToUpper(strings.TrimSpace(actor.Association)),
			SourceTime:             srcTime,
			ExpectedHeadSHA:        expectedHead,
			PRLess:                 cmd.PRLess,
			HoldKindResolved:       holdKind,
			HoldIDResolved:         holdID,
			HoldStartedAt:          &holdStartCopy,
			AcknowledgedReviewIDs:  ackReviews,
			AcknowledgedCIAttempts: ackCI,
		}
		target.History = append(target.History, entry)
		target.Epoch = newEpoch
		target.EpochStartedAt = &srcTime
		target.ActiveHold = false
		target.ActiveHoldID = ""
		target.ActiveHoldStartedAt = nil
		target.PendingReviews = part.remainingReviews
		target.PendingCIAttemptEvidence = part.remainingCI
		target.PendingReviewIDs = part.remainingReviewIDs
		target.PendingCIAttempts = part.remainingCIAttempts
		target.AcknowledgedReviewIDs = appendMissingInt64(target.AcknowledgedReviewIDs, ackReviews...)
		target.AcknowledgedCIAttempts = appendMissingCIAttempts(target.AcknowledgedCIAttempts, ackCI...)
		target.AppliedCommentIDs = appendMissingInt64(target.AppliedCommentIDs, c.CommentID)
		recordAppliedComment(cmdKey, c.CommentID)

		var prCopy *int
		if target.PR != nil {
			v := *target.PR
			prCopy = &v
		}
		receiptHoldStart := holdStartedAt
		receipt := AuthorityResetReceipt{
			Repository:             target.Repository,
			Issue:                  target.Issue,
			PR:                     prCopy,
			PRLess:                 cmd.PRLess,
			FromEpoch:              oldEpoch,
			ToEpoch:                newEpoch,
			CommentID:              c.CommentID,
			ActorID:                actor.ActorID,
			Author:                 actor.Login,
			AuthorAssociation:      strings.ToUpper(strings.TrimSpace(actor.Association)),
			SourceTime:             srcTime,
			ExpectedHeadSHA:        expectedHead,
			HoldIDResolved:         holdID,
			HoldStartedAt:          &receiptHoldStart,
			AcknowledgedReviewIDs:  ackReviews,
			AcknowledgedCIAttempts: ackCI,
		}
		res.AppliedResets = append(res.AppliedResets, receipt)
		res.ResetCount++
	}

	sortAuthorityTargets(res.Targets)
	if res.ResetCount > 0 {
		res.RoutingAction = AuthorityActionNone
		res.ReasonCode = "epoch_reset_applied"
		return res
	}

	// Check unlabel-alone notification.
	hasNeedsHumanUnlabel := false
	for _, ev := range in.UnlabelEvents {
		if strings.EqualFold(strings.TrimSpace(ev.Event), "unlabeled") &&
			strings.EqualFold(strings.TrimSpace(ev.Label), "needs-human") {
			hasNeedsHumanUnlabel = true
			break
		}
	}
	if hasNeedsHumanUnlabel && len(in.Comments) == 0 {
		res.UnlabelOnlyIgnored = true
		res.ReasonCode = "unlabel_alone_no_reset"
		return res
	}
	if len(res.RejectedCommands) > 0 {
		res.ReasonCode = res.RejectedCommands[len(res.RejectedCommands)-1].ReasonCode
	}
	return res
}

// AuthorityReviewEvidence is a lightweight verified review observation evaluated
// against an epoch reset boundary (including late deliveries after restart).
type AuthorityReviewEvidence struct {
	ReviewID  int64     `json:"review_id"`
	HeadSHA   string    `json:"head_sha"`
	CreatedAt time.Time `json:"created_at"`
}

// AuthorityCIAttemptEvidence is a lightweight verified CI attempt observation
// evaluated against an epoch reset boundary (including late deliveries).
type AuthorityCIAttemptEvidence struct {
	WorkflowRunID int64     `json:"workflow_run_id"`
	RunAttempt    int       `json:"run_attempt"`
	HeadSHA       string    `json:"head_sha"`
	SourceTime    time.Time `json:"source_time"`
}

// AuthorityEvidenceFilterResult reports active vs. excluded pre-decision
// evidence after applying a target's epoch watermark and acknowledged IDs.
type AuthorityEvidenceFilterResult struct {
	EvidenceStatus     string                       `json:"evidence_status"`
	RoutingAction      string                       `json:"routing_action"`
	MissingEvidence    []string                     `json:"missing_evidence,omitempty"`
	ActiveReviews      []AuthorityReviewEvidence    `json:"active_reviews"`
	ExcludedReviewIDs  []int64                      `json:"excluded_review_ids"`
	ActiveCIAttempts   []AuthorityCIAttemptEvidence `json:"active_ci_attempts"`
	ExcludedCIAttempts []AuthorityCIAttempt         `json:"excluded_ci_attempts"`
}

// FilterPostResetEvidence excludes pre-decision reviews and CI attempts
// (including late-delivered events after controller restarts) using both
// explicit acknowledged IDs and the epoch's immutable source watermark.
func FilterPostResetEvidence(
	target AuthorityEpochTargetState,
	reviews []AuthorityReviewEvidence,
	ciAttempts []AuthorityCIAttemptEvidence,
) AuthorityEvidenceFilterResult {
	out := AuthorityEvidenceFilterResult{
		EvidenceStatus:     EvidenceStatusComplete,
		RoutingAction:      AuthorityActionNone,
		ActiveReviews:      []AuthorityReviewEvidence{},
		ExcludedReviewIDs:  []int64{},
		ActiveCIAttempts:   []AuthorityCIAttemptEvidence{},
		ExcludedCIAttempts: []AuthorityCIAttempt{},
	}

	if !target.EpochKnown {
		out.EvidenceStatus = EvidenceStatusIndeterminate
		out.RoutingAction = AuthorityActionHoldIncomplete
		out.MissingEvidence = []string{"epoch_state"}
		return out
	}

	// If an epoch reset has occurred, we must have a valid epoch_started_at
	// watermark to evaluate late deliveries deterministically.
	if target.Epoch > 0 && (target.EpochStartedAt == nil || target.EpochStartedAt.IsZero()) {
		out.EvidenceStatus = EvidenceStatusIndeterminate
		out.RoutingAction = AuthorityActionHoldIncomplete
		out.MissingEvidence = []string{"epoch_started_at_watermark"}
		return out
	}

	ackReviews := make(map[int64]bool, len(target.AcknowledgedReviewIDs))
	for _, id := range target.AcknowledgedReviewIDs {
		if id > 0 {
			ackReviews[id] = true
		}
	}
	ackCI := make(map[AuthorityCIAttempt]bool, len(target.AcknowledgedCIAttempts))
	for _, a := range target.AcknowledgedCIAttempts {
		ackCI[a] = true
	}
	for _, h := range target.History {
		for _, id := range h.AcknowledgedReviewIDs {
			if id > 0 {
				ackReviews[id] = true
			}
		}
		for _, a := range h.AcknowledgedCIAttempts {
			ackCI[a] = true
		}
	}

	var missing []string
	for _, r := range reviews {
		if target.Epoch > 0 {
			if !r.CreatedAt.IsZero() {
				if r.CreatedAt.After(*target.EpochStartedAt) {
					out.ActiveReviews = append(out.ActiveReviews, r)
					continue
				}
				out.ExcludedReviewIDs = append(out.ExcludedReviewIDs, r.ReviewID)
				continue
			}
			if ackReviews[r.ReviewID] {
				out.ExcludedReviewIDs = append(out.ExcludedReviewIDs, r.ReviewID)
				continue
			}
			missing = append(missing, "review_source_timestamp")
			continue
		}
		if ackReviews[r.ReviewID] {
			out.ExcludedReviewIDs = append(out.ExcludedReviewIDs, r.ReviewID)
			continue
		}
		out.ActiveReviews = append(out.ActiveReviews, r)
	}

	for _, a := range ciAttempts {
		key := AuthorityCIAttempt{WorkflowRunID: a.WorkflowRunID, RunAttempt: a.RunAttempt}
		if target.Epoch > 0 {
			if !a.SourceTime.IsZero() {
				if a.SourceTime.After(*target.EpochStartedAt) {
					out.ActiveCIAttempts = append(out.ActiveCIAttempts, a)
					continue
				}
				out.ExcludedCIAttempts = append(out.ExcludedCIAttempts, key)
				continue
			}
			if ackCI[key] {
				out.ExcludedCIAttempts = append(out.ExcludedCIAttempts, key)
				continue
			}
			missing = append(missing, "ci_attempt_source_timestamp")
			continue
		}
		if ackCI[key] {
			out.ExcludedCIAttempts = append(out.ExcludedCIAttempts, key)
			continue
		}
		out.ActiveCIAttempts = append(out.ActiveCIAttempts, a)
	}

	out.ExcludedReviewIDs = dedupeSortInt64(out.ExcludedReviewIDs)
	out.ExcludedCIAttempts = dedupeSortCIAttempts(out.ExcludedCIAttempts)
	sort.Slice(out.ActiveReviews, func(i, j int) bool {
		if !out.ActiveReviews[i].CreatedAt.Equal(out.ActiveReviews[j].CreatedAt) {
			return out.ActiveReviews[i].CreatedAt.Before(out.ActiveReviews[j].CreatedAt)
		}
		return out.ActiveReviews[i].ReviewID < out.ActiveReviews[j].ReviewID
	})
	sort.Slice(out.ActiveCIAttempts, func(i, j int) bool {
		if out.ActiveCIAttempts[i].WorkflowRunID != out.ActiveCIAttempts[j].WorkflowRunID {
			return out.ActiveCIAttempts[i].WorkflowRunID < out.ActiveCIAttempts[j].WorkflowRunID
		}
		return out.ActiveCIAttempts[i].RunAttempt < out.ActiveCIAttempts[j].RunAttempt
	})

	if len(missing) > 0 {
		out.EvidenceStatus = EvidenceStatusIndeterminate
		out.RoutingAction = AuthorityActionHoldIncomplete
		out.MissingEvidence = dedupeSortStrings(missing)
		out.ActiveReviews = []AuthorityReviewEvidence{}
		out.ActiveCIAttempts = []AuthorityCIAttemptEvidence{}
	}
	return out
}

// AuthorityEvidenceDigestInput defines the canonical evidence inputs hashed
// into `evidence_digest` for independent adjudication binding.
type AuthorityEvidenceDigestInput struct {
	Repository    string               `json:"repository"`
	Issue         int                  `json:"issue"`
	PR            int                  `json:"pr"`
	HeadSHA       string               `json:"head_sha"`
	Epoch         int                  `json:"epoch"`
	PolicyVersion string               `json:"policy_version"`
	ReviewIDs     []int64              `json:"review_ids"`
	CIAttempts    []AuthorityCIAttempt `json:"ci_attempts"`
}

// ComputeAdjudicationEvidenceDigest computes the canonical lowercase 64-char
// SHA-256 hex digest over normalized target coordinates and sorted typed
// review/CI evidence IDs.
func ComputeAdjudicationEvidenceDigest(in AuthorityEvidenceDigestInput) string {
	reviewIDs := dedupeSortInt64(in.ReviewIDs)
	ciAttempts := dedupeSortCIAttempts(in.CIAttempts)

	var b strings.Builder
	b.WriteString(AuthorityEvidenceDigestDomainPrefixV1)
	b.WriteByte('\n')
	fmt.Fprintf(&b, "repository:%s\n", strings.ToLower(strings.TrimSpace(in.Repository)))
	fmt.Fprintf(&b, "issue:%d\n", in.Issue)
	fmt.Fprintf(&b, "pr:%d\n", in.PR)
	fmt.Fprintf(&b, "head_sha:%s\n", strings.ToLower(strings.TrimSpace(in.HeadSHA)))
	fmt.Fprintf(&b, "epoch:%d\n", in.Epoch)
	fmt.Fprintf(&b, "policy_version:%s\n", strings.TrimSpace(in.PolicyVersion))
	b.WriteString("review_ids:")
	for i, id := range reviewIDs {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(strconv.FormatInt(id, 10))
	}
	b.WriteByte('\n')
	b.WriteString("ci_attempts:")
	for i, a := range ciAttempts {
		if i > 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, "%d:%d", a.WorkflowRunID, a.RunAttempt)
	}
	b.WriteByte('\n')
	return sha256Hex(b.String())
}

// AuthorityAdjudicationEnvelope represents the `factory-adjudication/v1` JSON
// payload carried inside a standalone adjudication comment or submission.
type AuthorityAdjudicationEnvelope struct {
	Schema         string `json:"schema"`
	Repository     string `json:"repository"`
	Issue          int    `json:"issue"`
	PR             int    `json:"pr"`
	HeadSHA        string `json:"head_sha"`
	Epoch          *int   `json:"epoch"`
	PolicyVersion  string `json:"policy_version"`
	AssignmentID   string `json:"assignment_id"`
	EvidenceDigest string `json:"evidence_digest"`
	Verdict        string `json:"verdict"`
	Rationale      string `json:"rationale"`
}

// ParseAdjudicationEnvelope parses a standalone `<!-- planfi-adjudication: {...} -->`
// HTML comment envelope and validates all required `factory-adjudication/v1` fields.
func ParseAdjudicationEnvelope(raw string) (AuthorityAdjudicationEnvelope, error) {
	normalized := strings.TrimSpace(normalizeCanonicalText(raw))
	m := authorityAdjudicationEnvRe.FindStringSubmatch(normalized)
	if len(m) != 2 {
		return AuthorityAdjudicationEnvelope{}, fmt.Errorf("adjudication comment must be a standalone <!-- planfi-adjudication: {...} --> envelope")
	}
	var rec EscalationAdjudicationRecord
	if err := json.Unmarshal([]byte(m[1]), &rec); err != nil {
		return AuthorityAdjudicationEnvelope{}, fmt.Errorf("invalid adjudication JSON payload: %w", err)
	}
	env := AuthorityAdjudicationEnvelope{
		Schema:         rec.Schema,
		Repository:     rec.Repository,
		Issue:          rec.Issue,
		PR:             rec.PR,
		HeadSHA:        rec.HeadSHA,
		Epoch:          rec.Epoch,
		PolicyVersion:  rec.PolicyVersion,
		AssignmentID:   rec.AssignmentID,
		EvidenceDigest: rec.EvidenceDigest,
		Verdict:        rec.Verdict,
		Rationale:      rec.Rationale,
	}
	if err := ValidateAdjudicationEnvelope(env); err != nil {
		return AuthorityAdjudicationEnvelope{}, err
	}
	return env, nil
}

// ValidateAdjudicationEnvelope verifies that all required `factory-adjudication/v1`
// fields are present and well-formed, reusing the canonical
// EscalationAdjudicationRecord contract validator.
func ValidateAdjudicationEnvelope(env AuthorityAdjudicationEnvelope) error {
	rec := EscalationAdjudicationRecord{
		Schema:         strings.TrimSpace(env.Schema),
		Repository:     strings.TrimSpace(env.Repository),
		Issue:          env.Issue,
		PR:             env.PR,
		HeadSHA:        strings.TrimSpace(env.HeadSHA),
		Epoch:          env.Epoch,
		PolicyVersion:  strings.TrimSpace(env.PolicyVersion),
		AssignmentID:   strings.TrimSpace(env.AssignmentID),
		EvidenceDigest: strings.TrimSpace(env.EvidenceDigest),
		Verdict:        strings.TrimSpace(env.Verdict),
		Rationale:      strings.TrimSpace(env.Rationale),
	}
	if err := ValidateEscalationAdjudicationRecord(rec); err != nil {
		return err
	}
	if !authoritySHA256HexRe.MatchString(rec.EvidenceDigest) {
		return fmt.Errorf("evidence_digest must be a 64-character hexadecimal SHA-256 digest")
	}
	return nil
}

// AuthorityAdjudicationAssignment is the controller registry record binding an
// assignment_id to exact target coordinates, canonical evidence digest,
// assigned principal, and independent model family.
type AuthorityAdjudicationAssignment struct {
	AssignmentID           string     `json:"assignment_id"`
	Repository             string     `json:"repository"`
	Issue                  int        `json:"issue"`
	PR                     int        `json:"pr"`
	HeadSHA                string     `json:"head_sha"`
	Epoch                  int        `json:"epoch"`
	PolicyVersion          string     `json:"policy_version"`
	EvidenceDigest         string     `json:"evidence_digest"`
	AssignedPrincipal      string     `json:"assigned_principal"`
	AssignedModelFamily    string     `json:"assigned_model_family"`
	BuilderPrincipal       string     `json:"builder_principal"`
	BuilderModelFamily     string     `json:"builder_model_family"`
	Status                 string     `json:"status"`
	ConsumedBySubmissionID string     `json:"consumed_by_submission_id,omitempty"`
	CreatedAt              *time.Time `json:"created_at,omitempty"`
}

// AuthorityAdjudicationTargetState captures the live target head, epoch,
// policy version, evidence digest, and any pre-existing persistent
// financial/security hold. CurrentEpoch uses a pointer so an omitted or null
// JSON field cannot silently decode as a legitimate epoch zero.
type AuthorityAdjudicationTargetState struct {
	Repository            string `json:"repository"`
	Issue                 int    `json:"issue"`
	PR                    int    `json:"pr"`
	CurrentHeadSHA        string `json:"current_head_sha"`
	CurrentEpoch          *int   `json:"current_epoch"`
	CurrentPolicyVersion  string `json:"current_policy_version"`
	CurrentEvidenceDigest string `json:"current_evidence_digest"`
	PersistentHoldKind    string `json:"persistent_hold_kind,omitempty"`
	PersistentHoldReason  string `json:"persistent_hold_reason,omitempty"`
}

// AuthorityAdjudicationSubmission pairs a submitted adjudication envelope with
// controller-authenticated sender facts resolved from the controller registry
// (never trusting self-reported identity or shared GitHub logins alone).
type AuthorityAdjudicationSubmission struct {
	SubmissionID                   string                         `json:"submission_id"`
	SubmittedAt                    *time.Time                     `json:"submitted_at,omitempty"`
	RawComment                     string                         `json:"raw_comment,omitempty"`
	Envelope                       *AuthorityAdjudicationEnvelope `json:"envelope,omitempty"`
	SelfReportedIdentity           string                         `json:"self_reported_identity,omitempty"`
	AuthenticatedByController      bool                           `json:"authenticated_by_controller"`
	AuthenticatedSenderPrincipal   string                         `json:"authenticated_sender_principal,omitempty"`
	AuthenticatedSenderModelFamily string                         `json:"authenticated_sender_model_family,omitempty"`
	AuthenticatedSenderGitHubLogin string                         `json:"authenticated_sender_github_login,omitempty"`
	BuilderGitHubLogin             string                         `json:"builder_github_login,omitempty"`
}

// AuthorityAdjudicationInput is the deterministic input to VerifyAdjudication.
type AuthorityAdjudicationInput struct {
	Target     AuthorityAdjudicationTargetState `json:"target"`
	Submission AuthorityAdjudicationSubmission  `json:"submission"`
	Export     *AuthorityObservationExport      `json:"export"`
}

// AuthorityAdjudicationResult is the deterministic output of VerifyAdjudication.
type AuthorityAdjudicationResult struct {
	Schema                  string                            `json:"schema"`
	Repository              string                            `json:"repository"`
	Issue                   int                               `json:"issue"`
	PR                      int                               `json:"pr"`
	AssignmentID            string                            `json:"assignment_id,omitempty"`
	EvidenceStatus          string                            `json:"evidence_status"`
	Accepted                bool                              `json:"accepted"`
	Verdict                 string                            `json:"verdict,omitempty"`
	Grant                   string                            `json:"grant"`
	CorrectiveRetryGranted  bool                              `json:"corrective_retry_granted"`
	PersistentHoldPreserved bool                              `json:"persistent_hold_preserved,omitempty"`
	RoutingAction           string                            `json:"routing_action"`
	ReasonCode              string                            `json:"reason_code"`
	Detail                  string                            `json:"detail,omitempty"`
	MissingEvidence         []string                          `json:"missing_evidence,omitempty"`
	ReviewWaived            bool                              `json:"review_waived"`
	UpdatedAssignments      []AuthorityAdjudicationAssignment `json:"updated_assignments,omitempty"`
}

// VerifyAdjudication strictly verifies an adjudication submission against
// controller-authenticated registry assignments, model-family independence,
// target head/epoch/policy/evidence-digest binding, once-only consumption,
// and persistent financial/security human hold preservation.
//
// It is pure and never mutates its input export or assignments.
func VerifyAdjudication(in AuthorityAdjudicationInput) AuthorityAdjudicationResult {
	res := AuthorityAdjudicationResult{
		Schema:         SchemaAuthorityAdjudicationResultV1,
		Repository:     strings.TrimSpace(in.Target.Repository),
		Issue:          in.Target.Issue,
		PR:             in.Target.PR,
		EvidenceStatus: EvidenceStatusComplete,
		Accepted:       false,
		Grant:          "none",
		RoutingAction:  AuthorityActionNone,
		ReasonCode:     "adjudication_rejected",
		ReviewWaived:   false,
	}

	if in.Export != nil {
		res.UpdatedAssignments = cloneAdjudicationAssignments(in.Export.AdjudicationAssignments)
	}

	// 1. Validate controller export completeness fail-closed.
	missing := collectAdjudicationMissingEvidence(in)
	if len(missing) > 0 {
		res.EvidenceStatus = EvidenceStatusIndeterminate
		res.RoutingAction = AuthorityActionHoldIncomplete
		res.ReasonCode = "incomplete_adjudication_evidence"
		res.MissingEvidence = missing
		return res
	}

	// 2. Parse or validate factory-adjudication/v1 envelope.
	var env AuthorityAdjudicationEnvelope
	if strings.TrimSpace(in.Submission.RawComment) != "" {
		parsed, err := ParseAdjudicationEnvelope(in.Submission.RawComment)
		if err != nil {
			res.ReasonCode = "invalid_adjudication_envelope"
			res.Detail = err.Error()
			return preservePersistentHoldOnRejection(res, in.Target)
		}
		env = parsed
	} else if in.Submission.Envelope != nil {
		env = *in.Submission.Envelope
		if err := ValidateAdjudicationEnvelope(env); err != nil {
			res.ReasonCode = "invalid_adjudication_envelope"
			res.Detail = err.Error()
			return preservePersistentHoldOnRejection(res, in.Target)
		}
	} else {
		res.ReasonCode = "invalid_adjudication_envelope"
		res.Detail = "missing adjudication envelope"
		return preservePersistentHoldOnRejection(res, in.Target)
	}

	res.AssignmentID = strings.TrimSpace(env.AssignmentID)
	res.Verdict = strings.TrimSpace(env.Verdict)

	// 3. Reject self-reported / unauthenticated identity.
	if !in.Submission.AuthenticatedByController ||
		strings.TrimSpace(in.Submission.AuthenticatedSenderPrincipal) == "" ||
		strings.TrimSpace(in.Submission.AuthenticatedSenderModelFamily) == "" {
		res.ReasonCode = "self_reported_identity_rejected"
		res.Detail = "controller-authenticated sender principal and model family are required; self-reported identity cannot establish independence"
		return preservePersistentHoldOnRejection(res, in.Target)
	}

	// 4. Reject duplicate submission IDs globally in the export.
	subID := strings.TrimSpace(in.Submission.SubmissionID)
	if subID != "" {
		for _, prev := range in.Export.ConsumedSubmissionIDs {
			if strings.TrimSpace(prev) == subID {
				res.ReasonCode = "duplicate_adjudication_delivery"
				res.Detail = fmt.Sprintf("submission %q was already consumed", subID)
				return preservePersistentHoldOnRejection(res, in.Target)
			}
		}
	}

	// 5. Look up assignment_id in the controller's trusted registry.
	assignIdx := -1
	for i := range res.UpdatedAssignments {
		if strings.TrimSpace(res.UpdatedAssignments[i].AssignmentID) == res.AssignmentID {
			assignIdx = i
			break
		}
	}
	if assignIdx < 0 {
		res.ReasonCode = "missing_assignment"
		res.Detail = fmt.Sprintf("assignment %q not found in controller registry", res.AssignmentID)
		return preservePersistentHoldOnRejection(res, in.Target)
	}
	assign := &res.UpdatedAssignments[assignIdx]

	// 6. Enforce once-only consumption and current assignment status.
	status := strings.ToLower(strings.TrimSpace(assign.Status))
	if status == AdjudicationAssignmentConsumed {
		res.ReasonCode = "duplicate_adjudication_delivery"
		res.Detail = fmt.Sprintf("assignment %q has already been consumed", assign.AssignmentID)
		return preservePersistentHoldOnRejection(res, in.Target)
	}
	if status != AdjudicationAssignmentOpen {
		res.ReasonCode = "assignment_not_current"
		res.Detail = fmt.Sprintf("assignment %q is %q, not open", assign.AssignmentID, assign.Status)
		return preservePersistentHoldOnRejection(res, in.Target)
	}

	// 7. Verify controller-authenticated sender matches assigned_principal and
	// is distinct from a known builder_principal (supports shared GitHub-login
	// workflows where controller registry tracks distinct principals & model
	// families behind one GitHub account).
	senderPrincipal := strings.TrimSpace(in.Submission.AuthenticatedSenderPrincipal)
	assignedPrincipal := strings.TrimSpace(assign.AssignedPrincipal)
	builderPrincipal := strings.TrimSpace(assign.BuilderPrincipal)
	if senderPrincipal != assignedPrincipal {
		res.ReasonCode = "assigned_principal_mismatch"
		res.Detail = fmt.Sprintf("authenticated sender principal %q does not match assigned principal %q", senderPrincipal, assign.AssignedPrincipal)
		return preservePersistentHoldOnRejection(res, in.Target)
	}
	if builderPrincipal == "" {
		res.ReasonCode = "unverified_builder_principal"
		res.Detail = "builder principal must be resolved by controller registry to establish independence"
		return preservePersistentHoldOnRejection(res, in.Target)
	}
	if strings.EqualFold(senderPrincipal, builderPrincipal) || strings.EqualFold(assignedPrincipal, builderPrincipal) {
		res.ReasonCode = "same_builder_principal_rejected"
		res.Detail = fmt.Sprintf("adjudicator principal %q is not independent from builder principal %q", senderPrincipal, builderPrincipal)
		return preservePersistentHoldOnRejection(res, in.Target)
	}

	// 8. Verify independent model family via canonical NormalizeIndependenceGroup.
	senderFamily := NormalizeIndependenceGroup(in.Submission.AuthenticatedSenderModelFamily)
	assignedFamily := NormalizeIndependenceGroup(assign.AssignedModelFamily)
	builderFamily := NormalizeIndependenceGroup(assign.BuilderModelFamily)
	if senderFamily == "" || assignedFamily == "" || builderFamily == "" {
		res.ReasonCode = "unverified_model_family"
		res.Detail = "sender, assigned, and builder model families must all be resolved by controller registry"
		return preservePersistentHoldOnRejection(res, in.Target)
	}
	if senderFamily != assignedFamily {
		res.ReasonCode = "assigned_model_family_mismatch"
		res.Detail = fmt.Sprintf("sender model family %q does not match assigned family %q", senderFamily, assignedFamily)
		return preservePersistentHoldOnRejection(res, in.Target)
	}
	if senderFamily == builderFamily {
		res.ReasonCode = "same_model_family_rejected"
		res.Detail = fmt.Sprintf("adjudicator model family %q is not independent from builder family %q", senderFamily, builderFamily)
		return preservePersistentHoldOnRejection(res, in.Target)
	}

	// 9. Verify assignment binding to (repository, issue, pr, head_sha, epoch, policy_version, evidence_digest).
	if !strings.EqualFold(strings.TrimSpace(env.Repository), strings.TrimSpace(assign.Repository)) ||
		!strings.EqualFold(strings.TrimSpace(assign.Repository), strings.TrimSpace(in.Target.Repository)) ||
		env.Issue != assign.Issue || assign.Issue != in.Target.Issue ||
		env.PR != assign.PR || assign.PR != in.Target.PR {
		res.ReasonCode = "target_mismatch"
		res.Detail = "adjudication repository/issue/pr does not match assignment and target"
		return preservePersistentHoldOnRejection(res, in.Target)
	}

	envHead := strings.ToLower(strings.TrimSpace(env.HeadSHA))
	assignHead := strings.ToLower(strings.TrimSpace(assign.HeadSHA))
	targetHead := strings.ToLower(strings.TrimSpace(in.Target.CurrentHeadSHA))
	if envHead != assignHead {
		res.ReasonCode = "head_sha_mismatch"
		res.Detail = fmt.Sprintf("adjudication head_sha %s does not match assignment head_sha %s", envHead, assignHead)
		return preservePersistentHoldOnRejection(res, in.Target)
	}
	if targetHead != assignHead {
		res.ReasonCode = "late_adjudication_new_head"
		res.Detail = fmt.Sprintf("assignment head_sha %s is superseded by current head_sha %s", assignHead, targetHead)
		return preservePersistentHoldOnRejection(res, in.Target)
	}

	if *env.Epoch != assign.Epoch {
		res.ReasonCode = "epoch_mismatch"
		res.Detail = fmt.Sprintf("adjudication epoch %d does not match assignment epoch %d", *env.Epoch, assign.Epoch)
		return preservePersistentHoldOnRejection(res, in.Target)
	}
	if *in.Target.CurrentEpoch != assign.Epoch {
		res.ReasonCode = "stale_adjudication_epoch"
		res.Detail = fmt.Sprintf("assignment epoch %d is superseded by current epoch %d", assign.Epoch, *in.Target.CurrentEpoch)
		return preservePersistentHoldOnRejection(res, in.Target)
	}

	if strings.TrimSpace(env.PolicyVersion) != strings.TrimSpace(assign.PolicyVersion) {
		res.ReasonCode = "policy_version_mismatch"
		res.Detail = fmt.Sprintf("adjudication policy_version %q does not match assignment %q", env.PolicyVersion, assign.PolicyVersion)
		return preservePersistentHoldOnRejection(res, in.Target)
	}
	if strings.TrimSpace(in.Target.CurrentPolicyVersion) != strings.TrimSpace(assign.PolicyVersion) {
		res.ReasonCode = "policy_version_mismatch"
		res.Detail = fmt.Sprintf("assignment policy_version %q does not match current target policy %q", assign.PolicyVersion, in.Target.CurrentPolicyVersion)
		return preservePersistentHoldOnRejection(res, in.Target)
	}

	envDigest := strings.ToLower(strings.TrimSpace(env.EvidenceDigest))
	assignDigest := strings.ToLower(strings.TrimSpace(assign.EvidenceDigest))
	targetDigest := strings.ToLower(strings.TrimSpace(in.Target.CurrentEvidenceDigest))
	if envDigest != assignDigest || targetDigest != assignDigest {
		res.ReasonCode = "evidence_digest_mismatch"
		res.Detail = "adjudication evidence_digest does not match canonical assignment/target evidence digest"
		return preservePersistentHoldOnRejection(res, in.Target)
	}

	// 10. Preserve pre-existing persistent financial/security human holds until
	// resolved by their governing human authority.
	if isPersistentHumanHold(in.Target.PersistentHoldKind) {
		res.Accepted = false
		res.Grant = "none"
		res.CorrectiveRetryGranted = false
		res.PersistentHoldPreserved = true
		res.RoutingAction = AuthorityActionEscalateNeedsHuman
		res.ReasonCode = "persistent_human_hold_preserved"
		res.Detail = fmt.Sprintf("persistent %s hold cannot be overridden by adjudication; governing human authority is required", in.Target.PersistentHoldKind)
		return res
	}

	// 11. Accept verdict once-only and mark assignment consumed.
	assign.Status = AdjudicationAssignmentConsumed
	assign.ConsumedBySubmissionID = firstNonEmptyString(subID, fmt.Sprintf("adjudication:%s", assign.AssignmentID))
	res.Accepted = true
	res.ReviewWaived = false
	switch res.Verdict {
	case AdjudicationVerdictRemediate:
		res.Grant = "post_adjudication_remediation"
		res.CorrectiveRetryGranted = true
		res.RoutingAction = AuthorityActionCorrectiveRetry
		res.ReasonCode = "adjudication_remediate_accepted"
	case AdjudicationVerdictReplanSpec:
		res.Grant = "replan_spec"
		res.CorrectiveRetryGranted = false
		res.RoutingAction = AuthorityActionReplanSpec
		res.ReasonCode = "adjudication_replan_spec_accepted"
	case AdjudicationVerdictNeedsHuman:
		res.Grant = "needs_human"
		res.CorrectiveRetryGranted = false
		res.RoutingAction = AuthorityActionEscalateNeedsHuman
		res.ReasonCode = "adjudication_needs_human_accepted"
	}
	return res
}

func isPersistentHumanHold(kind string) bool {
	switch strings.TrimSpace(kind) {
	case AuthorityHoldKindFinancialAmbiguity, AuthorityHoldKindSecurityGate:
		return true
	default:
		return false
	}
}

func preservePersistentHoldOnRejection(res AuthorityAdjudicationResult, target AuthorityAdjudicationTargetState) AuthorityAdjudicationResult {
	if isPersistentHumanHold(target.PersistentHoldKind) {
		res.PersistentHoldPreserved = true
		res.RoutingAction = AuthorityActionEscalateNeedsHuman
	}
	res.ReviewWaived = false
	return res
}

func collectResetMissingEvidence(in AuthorityResetInput) []string {
	var missing []string
	if in.Export == nil {
		return []string{"controller_observation_export"}
	}
	if strings.TrimSpace(in.Export.Schema) != SchemaControllerObservationExportV1 {
		missing = append(missing, "unsupported_export_schema")
	}
	if strings.TrimSpace(in.Export.Repository) != "" &&
		strings.TrimSpace(in.Repository) != "" &&
		!strings.EqualFold(strings.TrimSpace(in.Export.Repository), strings.TrimSpace(in.Repository)) {
		missing = append(missing, "export_repository_mismatch")
	}
	if !in.Export.Complete {
		missing = append(missing, "controller_observation_export")
	}
	if !in.Export.ReceiptHistoryComplete {
		missing = append(missing, "receipt_history")
	}
	if !in.Export.TimelineComplete {
		missing = append(missing, "authenticated_timeline")
	}
	missing = append(missing, in.Export.MissingEvidence...)
	for _, t := range in.Targets {
		if !t.EpochKnown {
			missing = append(missing, "epoch_state")
		}
	}
	return dedupeSortStrings(missing)
}

func collectAdjudicationMissingEvidence(in AuthorityAdjudicationInput) []string {
	var missing []string
	if in.Export == nil {
		return []string{"controller_observation_export"}
	}
	if strings.TrimSpace(in.Export.Schema) != SchemaControllerObservationExportV1 {
		missing = append(missing, "unsupported_export_schema")
	}
	if strings.TrimSpace(in.Export.Repository) != "" &&
		strings.TrimSpace(in.Target.Repository) != "" &&
		!strings.EqualFold(strings.TrimSpace(in.Export.Repository), strings.TrimSpace(in.Target.Repository)) {
		missing = append(missing, "export_repository_mismatch")
	}
	if !in.Export.Complete {
		missing = append(missing, "controller_observation_export")
	}
	if !in.Export.AssignmentsComplete {
		missing = append(missing, "adjudication_assignments")
	}
	if !authorityFullSHARe.MatchString(strings.TrimSpace(in.Target.CurrentHeadSHA)) {
		missing = append(missing, "target_head_sha")
	}
	if in.Target.CurrentEpoch == nil || *in.Target.CurrentEpoch < 0 {
		missing = append(missing, "target_current_epoch")
	}
	if strings.TrimSpace(in.Target.CurrentPolicyVersion) == "" {
		missing = append(missing, "target_policy_version")
	}
	if !authoritySHA256HexRe.MatchString(strings.TrimSpace(in.Target.CurrentEvidenceDigest)) {
		missing = append(missing, "target_evidence_digest")
	}
	missing = append(missing, in.Export.MissingEvidence...)
	return dedupeSortStrings(missing)
}

func resolveAuthorizedActor(export *AuthorityObservationExport, c AuthorityCommentObservation) (AuthorityActorPermission, bool) {
	if export == nil {
		return AuthorityActorPermission{}, false
	}
	commentAssoc := strings.TrimSpace(c.AuthorAssociation)
	if commentAssoc != "" && !isExplicitlyTrustedAssociation(commentAssoc) {
		return AuthorityActorPermission{}, false
	}
	actorID := strings.TrimSpace(c.ActorID)
	login := strings.TrimSpace(c.Author)
	for _, a := range export.AuthorizedActors {
		matched := false
		if actorID != "" && strings.TrimSpace(a.ActorID) != "" {
			matched = strings.TrimSpace(a.ActorID) == actorID
			if matched && login != "" && strings.TrimSpace(a.Login) != "" && !strings.EqualFold(strings.TrimSpace(a.Login), login) {
				return AuthorityActorPermission{}, false
			}
		} else if login != "" && strings.TrimSpace(a.Login) != "" {
			matched = strings.EqualFold(strings.TrimSpace(a.Login), login)
		}
		if !matched {
			continue
		}
		if !isExplicitlyTrustedAssociation(a.Association) {
			return AuthorityActorPermission{}, false
		}
		return a, true
	}
	return AuthorityActorPermission{}, false
}

func findAuthorityTarget(targets []AuthorityEpochTargetState, repo string, issue int, pr *int, prLess bool) *AuthorityEpochTargetState {
	for i := range targets {
		t := &targets[i]
		if !strings.EqualFold(strings.TrimSpace(t.Repository), strings.TrimSpace(repo)) || t.Issue != issue {
			continue
		}
		if prLess {
			if t.PR == nil && t.PRLess {
				return t
			}
			continue
		}
		if pr != nil && t.PR != nil && *t.PR == *pr {
			return t
		}
	}
	return nil
}

func hasAnyOpenPRTarget(targets []AuthorityEpochTargetState, repo string, issue int) bool {
	for _, t := range targets {
		if !strings.EqualFold(strings.TrimSpace(t.Repository), strings.TrimSpace(repo)) || t.Issue != issue {
			continue
		}
		if t.PR != nil && *t.PR > 0 {
			return true
		}
	}
	return false
}

func cloneAuthorityTargets(in []AuthorityEpochTargetState) []AuthorityEpochTargetState {
	out := make([]AuthorityEpochTargetState, len(in))
	for i, t := range in {
		cp := t
		if t.PR != nil {
			v := *t.PR
			cp.PR = &v
		}
		if t.ProvablyPRLess != nil {
			v := *t.ProvablyPRLess
			cp.ProvablyPRLess = &v
		}
		if t.EpochStartedAt != nil {
			v := *t.EpochStartedAt
			cp.EpochStartedAt = &v
		}
		if t.ActiveHoldStartedAt != nil {
			v := *t.ActiveHoldStartedAt
			cp.ActiveHoldStartedAt = &v
		}
		if len(t.OpenPRNumbers) > 0 {
			cp.OpenPRNumbers = append([]int(nil), t.OpenPRNumbers...)
		}
		if len(t.PendingReviews) > 0 {
			cp.PendingReviews = append([]AuthorityReviewEvidence(nil), t.PendingReviews...)
		}
		if len(t.PendingCIAttemptEvidence) > 0 {
			cp.PendingCIAttemptEvidence = append([]AuthorityCIAttemptEvidence(nil), t.PendingCIAttemptEvidence...)
		}
		if len(t.PendingReviewIDs) > 0 {
			cp.PendingReviewIDs = append([]int64(nil), t.PendingReviewIDs...)
		}
		if len(t.PendingCIAttempts) > 0 {
			cp.PendingCIAttempts = append([]AuthorityCIAttempt(nil), t.PendingCIAttempts...)
		}
		cp.AcknowledgedReviewIDs = cloneInt64SliceVerbatim(t.AcknowledgedReviewIDs)
		cp.AcknowledgedCIAttempts = cloneCIAttemptSliceVerbatim(t.AcknowledgedCIAttempts)
		cp.AppliedCommentIDs = cloneInt64SliceVerbatim(t.AppliedCommentIDs)
		cp.History = make([]AuthorityEpochHistoryEntry, len(t.History))
		for j, h := range t.History {
			hc := h
			if h.HoldStartedAt != nil {
				v := *h.HoldStartedAt
				hc.HoldStartedAt = &v
			}
			hc.AcknowledgedReviewIDs = cloneInt64SliceVerbatim(h.AcknowledgedReviewIDs)
			hc.AcknowledgedCIAttempts = cloneCIAttemptSliceVerbatim(h.AcknowledgedCIAttempts)
			cp.History[j] = hc
		}
		out[i] = cp
	}
	return out
}

type pendingEvidencePartition struct {
	ackReviews          []int64
	ackCI               []AuthorityCIAttempt
	remainingReviews    []AuthorityReviewEvidence
	remainingCI         []AuthorityCIAttemptEvidence
	remainingReviewIDs  []int64
	remainingCIAttempts []AuthorityCIAttempt
}

func partitionPendingEvidenceAtDecisionTime(target *AuthorityEpochTargetState, decisionTime time.Time) (pendingEvidencePartition, []string) {
	var out pendingEvidencePartition
	var missing []string

	reviewTimeByID := make(map[int64]time.Time, len(target.PendingReviews))
	var ackReviewIDs []int64
	for _, r := range target.PendingReviews {
		if r.ReviewID <= 0 || r.CreatedAt.IsZero() {
			missing = append(missing, "pending_review_source_timestamp")
			continue
		}
		reviewTimeByID[r.ReviewID] = r.CreatedAt.UTC()
		if !r.CreatedAt.After(decisionTime) {
			ackReviewIDs = append(ackReviewIDs, r.ReviewID)
		} else {
			out.remainingReviews = append(out.remainingReviews, r)
		}
	}
	for _, rid := range target.PendingReviewIDs {
		if rid <= 0 {
			missing = append(missing, "pending_review_source_timestamp")
			continue
		}
		ts, ok := reviewTimeByID[rid]
		if !ok {
			missing = append(missing, "pending_review_source_timestamp")
			continue
		}
		if !ts.After(decisionTime) {
			ackReviewIDs = append(ackReviewIDs, rid)
		} else {
			out.remainingReviewIDs = append(out.remainingReviewIDs, rid)
		}
	}

	ciTimeByKey := make(map[AuthorityCIAttempt]time.Time, len(target.PendingCIAttemptEvidence))
	var ackCI []AuthorityCIAttempt
	for _, a := range target.PendingCIAttemptEvidence {
		if a.WorkflowRunID <= 0 || a.RunAttempt <= 0 || a.SourceTime.IsZero() {
			missing = append(missing, "pending_ci_attempt_source_timestamp")
			continue
		}
		key := AuthorityCIAttempt{WorkflowRunID: a.WorkflowRunID, RunAttempt: a.RunAttempt}
		ciTimeByKey[key] = a.SourceTime.UTC()
		if !a.SourceTime.After(decisionTime) {
			ackCI = append(ackCI, key)
		} else {
			out.remainingCI = append(out.remainingCI, a)
		}
	}
	for _, a := range target.PendingCIAttempts {
		if a.WorkflowRunID <= 0 || a.RunAttempt <= 0 {
			missing = append(missing, "pending_ci_attempt_source_timestamp")
			continue
		}
		ts, ok := ciTimeByKey[a]
		if !ok {
			missing = append(missing, "pending_ci_attempt_source_timestamp")
			continue
		}
		if !ts.After(decisionTime) {
			ackCI = append(ackCI, a)
		} else {
			out.remainingCIAttempts = append(out.remainingCIAttempts, a)
		}
	}

	if len(missing) > 0 {
		return pendingEvidencePartition{}, dedupeSortStrings(missing)
	}

	out.ackReviews = dedupeSortInt64(ackReviewIDs)
	out.ackCI = dedupeSortCIAttempts(ackCI)
	return out, nil
}

func isPRLessImplementationHoldKind(kind string) bool {
	switch strings.TrimSpace(kind) {
	case AuthorityHoldKindPRLessImplementation, AuthorityHoldKindImplementationDefect:
		return true
	default:
		return false
	}
}

func authorityTargetKey(repo string, issue int, pr *int, prLess bool) string {
	repoPart := strings.ToLower(strings.TrimSpace(repo))
	if prLess || pr == nil {
		return fmt.Sprintf("%s#%d:pr=none", repoPart, issue)
	}
	return fmt.Sprintf("%s#%d:pr=%d", repoPart, issue, *pr)
}

func cloneInt64SliceVerbatim(in []int64) []int64 {
	if in == nil {
		return nil
	}
	out := make([]int64, len(in))
	copy(out, in)
	return out
}

func cloneCIAttemptSliceVerbatim(in []AuthorityCIAttempt) []AuthorityCIAttempt {
	if in == nil {
		return nil
	}
	out := make([]AuthorityCIAttempt, len(in))
	copy(out, in)
	return out
}

func appendMissingInt64(dst []int64, vals ...int64) []int64 {
	if dst == nil {
		dst = []int64{}
	}
	seen := make(map[int64]bool, len(dst))
	for _, v := range dst {
		seen[v] = true
	}
	for _, v := range vals {
		if seen[v] {
			continue
		}
		seen[v] = true
		dst = append(dst, v)
	}
	return dst
}

func appendMissingCIAttempts(dst []AuthorityCIAttempt, vals ...AuthorityCIAttempt) []AuthorityCIAttempt {
	if dst == nil {
		dst = []AuthorityCIAttempt{}
	}
	seen := make(map[AuthorityCIAttempt]bool, len(dst))
	for _, v := range dst {
		seen[v] = true
	}
	for _, v := range vals {
		if seen[v] {
			continue
		}
		seen[v] = true
		dst = append(dst, v)
	}
	return dst
}

func cloneAdjudicationAssignments(in []AuthorityAdjudicationAssignment) []AuthorityAdjudicationAssignment {
	if len(in) == 0 {
		return nil
	}
	out := make([]AuthorityAdjudicationAssignment, len(in))
	for i, a := range in {
		cp := a
		if a.CreatedAt != nil {
			v := *a.CreatedAt
			cp.CreatedAt = &v
		}
		out[i] = cp
	}
	return out
}

func sortAuthorityTargets(targets []AuthorityEpochTargetState) {
	sort.Slice(targets, func(i, j int) bool {
		if targets[i].Issue != targets[j].Issue {
			return targets[i].Issue < targets[j].Issue
		}
		if targets[i].PR == nil && targets[j].PR != nil {
			return true
		}
		if targets[i].PR != nil && targets[j].PR == nil {
			return false
		}
		if targets[i].PR != nil && targets[j].PR != nil && *targets[i].PR != *targets[j].PR {
			return *targets[i].PR < *targets[j].PR
		}
		return targets[i].Repository < targets[j].Repository
	})
}

func dedupeSortInt64(in []int64) []int64 {
	if len(in) == 0 {
		return []int64{}
	}
	seen := make(map[int64]bool, len(in))
	out := make([]int64, 0, len(in))
	for _, v := range in {
		if seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

func dedupeSortCIAttempts(in []AuthorityCIAttempt) []AuthorityCIAttempt {
	if len(in) == 0 {
		return []AuthorityCIAttempt{}
	}
	seen := make(map[AuthorityCIAttempt]bool, len(in))
	out := make([]AuthorityCIAttempt, 0, len(in))
	for _, v := range in {
		if seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].WorkflowRunID != out[j].WorkflowRunID {
			return out[i].WorkflowRunID < out[j].WorkflowRunID
		}
		return out[i].RunAttempt < out[j].RunAttempt
	})
	return out
}

func dedupeSortStrings(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}

func firstNonEmptyString(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}
