package factorycontrol

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"
)

// ErrInvalidClosureDigestPayload is returned when canonical closure digest
// inputs are incomplete or violate capability-graph/v1 invariants.
var ErrInvalidClosureDigestPayload = errors.New("invalid capability graph closure digest payload")

// CapabilityGraphPRTarget declares an optional required PR target (repository,
// target branch, or explicit PR number) for a multi-PR or branch-pinned slice.
type CapabilityGraphPRTarget struct {
	Repository   string `json:"repository,omitempty"`
	Number       int    `json:"number,omitempty"`
	TargetBranch string `json:"target_branch,omitempty"`
}

// CapabilityGraphSliceRequirement declares optional per-slice merge
// requirements (target branch, multi-PR count/targets, or slice role).
type CapabilityGraphSliceRequirement struct {
	TargetBranch    string                    `json:"target_branch,omitempty"`
	RequiredPRCount int                       `json:"required_pr_count,omitempty"`
	RequiredPRs     []CapabilityGraphPRTarget `json:"required_prs,omitempty"`
	Role            string                    `json:"role,omitempty"`
}

// CapabilityGraphLegacyClosureProof supplies optional recorded proof that a
// legacy prerequisite completeness report (predating closure_digest) covers
// the prerequisite's current closure.
type CapabilityGraphLegacyClosureProof struct {
	RecordedRevision string `json:"recorded_revision"`
	ClosureDigest    string `json:"closure_digest,omitempty"`
	CoversClosure    bool   `json:"covers_closure"`
}

// CapabilityGraphProofRevocation records a trusted revocation or reopen
// invalidation for a capability or prerequisite proof.
type CapabilityGraphProofRevocation struct {
	Target            CapabilityGraphRepoIssueRef `json:"target"`
	Actor             string                      `json:"actor,omitempty"`
	AuthorAssociation string                      `json:"author_association,omitempty"`
	Reason            string                      `json:"reason,omitempty"`
	RevokedAt         time.Time                   `json:"revoked_at,omitempty"`
	RevalidatedAt     *time.Time                  `json:"revalidated_at,omitempty"`
}

// CapabilityGraphEvidenceOptions configures offline ADR resolution, assigned
// reviewer checks, multi-PR slice requirements, legacy prerequisite proofs,
// and explicit proof revocations for ResolveParentCapabilityEvidence.
type CapabilityGraphEvidenceOptions struct {
	ADRRootDir              string
	ADRDir                  string
	ADRDocuments            map[string]string
	AssignedReviewerByIssue map[CapabilityGraphRepoIssueRef]string
	AssignedGroupByIssue    map[CapabilityGraphRepoIssueRef]string
	SliceRequirements       map[string]CapabilityGraphSliceRequirement
	LegacyClosureProofs     map[CapabilityGraphRepoIssueRef]CapabilityGraphLegacyClosureProof
	Revocations             []CapabilityGraphProofRevocation
}

// CapabilityGraphPrerequisiteEvidence records bounded transitive prerequisite
// resolution and completeness verification evidence for one prerequisite.
type CapabilityGraphPrerequisiteEvidence struct {
	Prerequisite    CapabilityGraphRepoIssueRef `json:"prerequisite"`
	Depth           int                         `json:"depth"`
	Verified        bool                        `json:"verified"`
	CompletenessSHA string                      `json:"completeness_sha,omitempty"`
	ClosureBinding  string                      `json:"closure_binding,omitempty"`
	LegacyAccepted  bool                        `json:"legacy_accepted,omitempty"`
	Reviewer        string                      `json:"reviewer,omitempty"`
	Gaps            []CapabilityGraphGap        `json:"gaps,omitempty"`
}

// CapabilityGraphClosureSlicePR is one proved merged PR entry inside the
// canonical RFC 8785 closure_digest payload.
type CapabilityGraphClosureSlicePR struct {
	MergeSHA   string `json:"merge_sha"`
	Number     int    `json:"number"`
	Repository string `json:"repository"`
}

// CapabilityGraphClosureSlice is one required or corrective slice entry inside
// the canonical RFC 8785 closure_digest payload.
type CapabilityGraphClosureSlice struct {
	Issue      int                             `json:"issue"`
	PRs        []CapabilityGraphClosureSlicePR `json:"prs"`
	Repository string                          `json:"repository"`
	Role       string                          `json:"role"`
	SliceKey   string                          `json:"slice_key"`
}

// CapabilityGraphClosurePrerequisite is one verified prerequisite binding
// inside the canonical RFC 8785 closure_digest payload.
type CapabilityGraphClosurePrerequisite struct {
	ClosureBinding  string `json:"closure_binding"`
	CompletenessSHA string `json:"completeness_sha"`
	Number          int    `json:"number"`
	Repository      string `json:"repository"`
}

// CapabilityGraphClosurePayload is the canonical versioned record serialized
// with RFC 8785 (JCS) and hashed with SHA-256 to compute closure_digest.
// Evidence timestamps, unrelated branch-tip commits, page order, and tick IDs
// are strictly excluded (ADR-0005 INV-0005-02).
type CapabilityGraphClosurePayload struct {
	ADRDigestSHA256  string                               `json:"adr_digest_sha256"`
	Domain           string                               `json:"domain"`
	Parent           CapabilityGraphRepoIssueRef          `json:"parent"`
	Prerequisites    []CapabilityGraphClosurePrerequisite `json:"prerequisites"`
	Project          string                               `json:"project"`
	Slices           []CapabilityGraphClosureSlice        `json:"slices"`
	SpecDigestSHA256 string                               `json:"spec_digest_sha256"`
}

// ClosureDigestResult captures the canonical RFC 8785 UTF-8 JSON and lowercase
// SHA-256 closure_digest for a proved closure, or explicit non-actionable /
// suspended status when proof is incomplete or revoked.
type ClosureDigestResult struct {
	Actionable    bool                           `json:"actionable"`
	Digest        string                         `json:"digest,omitempty"`
	CanonicalJSON string                         `json:"canonical_json,omitempty"`
	Payload       *CapabilityGraphClosurePayload `json:"payload,omitempty"`
	Suspended     bool                           `json:"suspended,omitempty"`
	Reason        string                         `json:"reason,omitempty"`
	Gaps          []CapabilityGraphGap           `json:"gaps,omitempty"`
}

// CapabilityGraphParentEvidence holds the deterministically verified evidence
// for one parent capability (declarations, child slice merge proofs, bounded
// transitive prerequisites, reopen/revocation state, and closure_digest).
type CapabilityGraphParentEvidence struct {
	Project                     string                                `json:"project"`
	Parent                      CapabilityGraphRepoIssueRef           `json:"parent"`
	SpecDigestSHA256            string                                `json:"spec_digest_sha256,omitempty"`
	ADRDigestSHA256             string                                `json:"adr_digest_sha256,omitempty"`
	ApprovedADRIDs              []string                              `json:"approved_adr_ids,omitempty"`
	DeclaredRequiredCount       int                                   `json:"declared_required_count"`
	DeclaredCorrectiveCount     int                                   `json:"declared_corrective_count"`
	ProvedMergedCount           int                                   `json:"proved_merged_count"`
	ProvedCorrectiveMergedCount int                                   `json:"proved_corrective_merged_count"`
	Slices                      []CapabilityGraphSliceEvidence        `json:"slices,omitempty"`
	Prerequisites               []CapabilityGraphPrerequisiteEvidence `json:"prerequisites,omitempty"`
	AllPrerequisitesVerified    bool                                  `json:"all_prerequisites_verified"`
	Suspended                   bool                                  `json:"suspended,omitempty"`
	SuspensionReason            string                                `json:"suspension_reason,omitempty"`
	ClosureProved               bool                                  `json:"closure_proved"`
	ClosureDigest               ClosureDigestResult                   `json:"closure_digest"`
	Gaps                        []CapabilityGraphGap                  `json:"gaps,omitempty"`
	IgnoredUntrustedEvidence    int                                   `json:"ignored_untrusted_evidence,omitempty"`
}

// capabilityGraphSliceDecl extends PlannedSlice/SliceMeta JSON decoding with
// optional target-branch and multi-PR fields without mutating legacy structs.
type capabilityGraphSliceDecl struct {
	Key              string                    `json:"key,omitempty"`
	SliceKey         string                    `json:"slice_key,omitempty"`
	ParentCapability int                       `json:"parent_capability,omitempty"`
	IsCorrective     bool                      `json:"is_corrective,omitempty"`
	TargetBranch     string                    `json:"target_branch,omitempty"`
	RequiredPRCount  int                       `json:"required_pr_count,omitempty"`
	RequiredPRs      []CapabilityGraphPRTarget `json:"required_prs,omitempty"`
	Role             string                    `json:"role,omitempty"`
}

type capabilityGraphDecompositionDecl struct {
	CapabilityIssue int                        `json:"capability_issue"`
	Slices          []capabilityGraphSliceDecl `json:"slices"`
}

type capabilityGraphReportExtras struct {
	ClosureDigest    string `json:"closure_digest,omitempty"`
	SpecDigestSHA256 string `json:"spec_digest_sha256,omitempty"`
	Reviewer         string `json:"reviewer,omitempty"`
	ReviewerGroup    string `json:"reviewer_group,omitempty"`
}

type observedCompletenessReport struct {
	report            CompletenessReport
	extras            capabilityGraphReportExtras
	author            string
	authorAssociation string
	commentID         int64
	createdAt         time.Time
}

// isCapabilityGraphTrustedActor reuses isTrustedAssociation and tightens live
// mode so explicit OWNER, MEMBER, or COLLABORATOR attribution is mandatory.
func isCapabilityGraphTrustedActor(assoc string, liveMode bool) bool {
	if !isTrustedAssociation(assoc) {
		return false
	}
	if liveMode {
		return isExplicitlyTrustedAssociation(assoc)
	}
	return true
}

func allowedRepositorySet(input CapabilityGraphInput) map[string]bool {
	set := make(map[string]bool)
	if len(input.Policy.AllowedRepositories) > 0 {
		for _, r := range input.Policy.AllowedRepositories {
			if norm := strings.ToLower(strings.TrimSpace(r)); isValidRepoSlug(norm) {
				set[norm] = true
			}
		}
		return set
	}
	if len(input.Policy.ProjectRepositories) > 0 {
		for _, r := range input.Policy.ProjectRepositories {
			if norm := strings.ToLower(strings.TrimSpace(r)); isValidRepoSlug(norm) {
				set[norm] = true
			}
		}
		return set
	}
	for _, r := range input.Repositories {
		if norm := strings.ToLower(strings.TrimSpace(r)); isValidRepoSlug(norm) {
			set[norm] = true
		}
	}
	return set
}

func allowedTargetBranchSet(policy CapabilityGraphPolicy) map[string]bool {
	set := make(map[string]bool, len(policy.AllowedTargetBranches))
	for _, b := range policy.AllowedTargetBranches {
		if norm := strings.TrimSpace(b); norm != "" {
			set[norm] = true
		}
	}
	return set
}

func allowedEdgeSourceSet(policy CapabilityGraphPolicy) map[string]bool {
	set := make(map[string]bool, len(policy.AllowedEdgeSources))
	for _, s := range policy.AllowedEdgeSources {
		norm := strings.TrimSpace(s)
		if IsValidCapabilityGraphEdgeSource(norm) {
			set[norm] = true
		}
	}
	return set
}

func normalizeIssueRefWithMode(repo string, number int, fallbackRepo string, liveMode bool) (CapabilityGraphRepoIssueRef, bool) {
	normRepo := strings.ToLower(strings.TrimSpace(repo))
	if normRepo == "" {
		if liveMode {
			return CapabilityGraphRepoIssueRef{Number: number}, false
		}
		normRepo = strings.ToLower(strings.TrimSpace(fallbackRepo))
	}
	ref := CapabilityGraphRepoIssueRef{Repository: normRepo, Number: number}
	return ref, ref.Valid()
}

// collectIssueComments merges paginated comments and direct Issue.Comments in
// deterministic chronological order, enforcing MaxCommentPages and surfacing
// comment_page_unreadable gaps on read errors, missing continuations, or overruns.
func collectIssueComments(obs CapabilityGraphIssueObservation, scope string, ref CapabilityGraphRepoIssueRef, policy CapabilityGraphPolicy) ([]Comment, []CapabilityGraphGap) {
	var gaps []CapabilityGraphGap
	pages := append([]CapabilityGraphCommentPage(nil), obs.CommentPages...)
	sort.Slice(pages, func(i, j int) bool {
		return pages[i].Page < pages[j].Page
	})

	if obs.Observation != nil && obs.Observation.Comments != nil && !collectionObservationComplete(obs.Observation.Comments) {
		gaps = append(gaps, CapabilityGraphGap{
			Code:           CapabilityGraphGapCommentPageUnreadable,
			Scope:          scope,
			Repository:     ref.Repository,
			Issue:          ref.Number,
			Source:         fmt.Sprintf("github/%s/issues/%d/comments", ref.Repository, ref.Number),
			Message:        "issue comment observation is incomplete or truncated",
			RecoveryAction: "Re-fetch all comment pages for the issue before retrying evaluation.",
		})
	}

	if policy.MaxCommentPages > 0 && len(pages) > policy.MaxCommentPages {
		gaps = append(gaps, CapabilityGraphGap{
			Code:           CapabilityGraphGapCommentPageUnreadable,
			Scope:          scope,
			Repository:     ref.Repository,
			Issue:          ref.Number,
			Source:         fmt.Sprintf("github/%s/issues/%d/comments", ref.Repository, ref.Number),
			Message:        fmt.Sprintf("comment page count %d exceeds max_comment_pages (%d)", len(pages), policy.MaxCommentPages),
			RecoveryAction: "Increase max_comment_pages within policy bounds or archive stale comments.",
		})
		pages = pages[:policy.MaxCommentPages]
	}

	pageNumbers := make(map[int]bool, len(pages))
	for _, p := range pages {
		pageNumbers[p.Page] = true
	}

	seenIDs := make(map[int64]bool)
	var all []Comment
	addComment := func(c Comment) {
		if c.ID > 0 {
			if seenIDs[c.ID] {
				return
			}
			seenIDs[c.ID] = true
		}
		all = append(all, c)
	}

	for _, p := range pages {
		if policy.MaxCommentPages > 0 && p.Page > policy.MaxCommentPages {
			gaps = append(gaps, CapabilityGraphGap{
				Code:           CapabilityGraphGapCommentPageUnreadable,
				Scope:          scope,
				Repository:     ref.Repository,
				Issue:          ref.Number,
				Source:         fmt.Sprintf("github/%s/issues/%d/comments/page/%d", ref.Repository, ref.Number, p.Page),
				Message:        fmt.Sprintf("comment page %d exceeds max_comment_pages (%d)", p.Page, policy.MaxCommentPages),
				RecoveryAction: "Increase max_comment_pages within policy bounds.",
			})
			continue
		}
		if strings.TrimSpace(p.ReadError) != "" {
			gaps = append(gaps, CapabilityGraphGap{
				Code:           CapabilityGraphGapCommentPageUnreadable,
				Scope:          scope,
				Repository:     ref.Repository,
				Issue:          ref.Number,
				Source:         fmt.Sprintf("github/%s/issues/%d/comments/page/%d", ref.Repository, ref.Number, p.Page),
				Message:        fmt.Sprintf("comment page %d unreadable: %s", p.Page, strings.TrimSpace(p.ReadError)),
				RecoveryAction: "Retry reading the failed comment page before evaluating declarations.",
			})
			continue
		}
		if p.HasNextPage {
			next := p.NextPage
			if next <= 0 {
				next = p.Page + 1
			}
			if !pageNumbers[next] {
				gaps = append(gaps, CapabilityGraphGap{
					Code:           CapabilityGraphGapCommentPageUnreadable,
					Scope:          scope,
					Repository:     ref.Repository,
					Issue:          ref.Number,
					Source:         fmt.Sprintf("github/%s/issues/%d/comments/page/%d", ref.Repository, ref.Number, next),
					Message:        fmt.Sprintf("comment pagination truncated after page %d (missing page %d)", p.Page, next),
					RecoveryAction: "Continue comment pagination to exhaustion before evaluating.",
				})
			}
		}
		for _, c := range p.Comments {
			addComment(c)
		}
	}
	for _, c := range obs.Comments {
		addComment(c)
	}

	return sortedCommentsChronological(all), gaps
}

func extractMarkerPayloads(text, marker string) []string {
	prefix := "<!-- " + marker + ":"
	var out []string
	search := text
	for {
		idx := strings.Index(search, prefix)
		if idx < 0 {
			break
		}
		rest := search[idx+len(prefix):]
		end := strings.Index(rest, "-->")
		if end < 0 {
			break
		}
		out = append(out, strings.TrimSpace(rest[:end]))
		search = rest[end+3:]
	}
	return out
}

func extractTrustedJSONMarkers[T any](obs CapabilityGraphIssueObservation, comments []Comment, marker string, liveMode bool) (trusted []T, untrustedCount int) {
	if obs.Body != "" {
		payloads := extractMarkerPayloads(obs.Body, marker)
		if len(payloads) > 0 {
			if isCapabilityGraphTrustedActor(obs.AuthorAssociation, liveMode) {
				for _, p := range payloads {
					var v T
					if err := json.Unmarshal([]byte(p), &v); err == nil {
						trusted = append(trusted, v)
					}
				}
			} else {
				untrustedCount += len(payloads)
			}
		}
	}
	for _, c := range comments {
		if c.Body == "" {
			continue
		}
		payloads := extractMarkerPayloads(c.Body, marker)
		if len(payloads) == 0 {
			continue
		}
		if !isCapabilityGraphTrustedActor(c.AuthorAssociation, liveMode) {
			untrustedCount += len(payloads)
			continue
		}
		for _, p := range payloads {
			var v T
			if err := json.Unmarshal([]byte(p), &v); err == nil {
				trusted = append(trusted, v)
			}
		}
	}
	return trusted, untrustedCount
}

func extractTrustedCompletenessReports(obs CapabilityGraphIssueObservation, comments []Comment, liveMode bool) ([]observedCompletenessReport, int) {
	var trusted []observedCompletenessReport
	untrustedCount := 0

	if obs.Body != "" {
		payloads := extractMarkerPayloads(obs.Body, "planfi-completeness-report")
		if len(payloads) > 0 {
			if isCapabilityGraphTrustedActor(obs.AuthorAssociation, liveMode) {
				for _, p := range payloads {
					var rep CompletenessReport
					if err := json.Unmarshal([]byte(p), &rep); err == nil {
						var extras capabilityGraphReportExtras
						_ = json.Unmarshal([]byte(p), &extras)
						trusted = append(trusted, observedCompletenessReport{
							report:            rep,
							extras:            extras,
							author:            obs.Author,
							authorAssociation: obs.AuthorAssociation,
							createdAt:         obs.CreatedAt,
						})
					}
				}
			} else {
				untrustedCount += len(payloads)
			}
		}
	}

	for _, c := range comments {
		if c.Body == "" {
			continue
		}
		payloads := extractMarkerPayloads(c.Body, "planfi-completeness-report")
		if len(payloads) == 0 {
			continue
		}
		if !isCapabilityGraphTrustedActor(c.AuthorAssociation, liveMode) {
			untrustedCount += len(payloads)
			continue
		}
		for _, p := range payloads {
			var rep CompletenessReport
			if err := json.Unmarshal([]byte(p), &rep); err == nil {
				var extras capabilityGraphReportExtras
				_ = json.Unmarshal([]byte(p), &extras)
				trusted = append(trusted, observedCompletenessReport{
					report:            rep,
					extras:            extras,
					author:            c.Author,
					authorAssociation: c.AuthorAssociation,
					commentID:         c.ID,
					createdAt:         c.CreatedAt,
				})
			}
		}
	}

	// Fallback to pre-parsed Issue.CompletenessReports only when no trusted
	// comment reports were observed and the issue itself has trusted authority.
	if len(trusted) == 0 && len(obs.CompletenessReports) > 0 {
		if isCapabilityGraphTrustedActor(obs.AuthorAssociation, liveMode) {
			for _, rep := range obs.CompletenessReports {
				trusted = append(trusted, observedCompletenessReport{
					report:            rep,
					author:            obs.Author,
					authorAssociation: obs.AuthorAssociation,
					createdAt:         rep.VerifiedAt,
				})
			}
		} else {
			untrustedCount += len(obs.CompletenessReports)
		}
	}

	return trusted, untrustedCount
}

func extractTrustedProofRevocations(obs CapabilityGraphIssueObservation, comments []Comment, liveMode bool) ([]CapabilityGraphProofRevocation, int) {
	return extractTrustedJSONMarkers[CapabilityGraphProofRevocation](obs, comments, "planfi-proof-revocation", liveMode)
}

// ResolveParentCapabilityEvidence resolves authoritative declarations,
// qualifying merged PR edges, multi-PR slice requirements, bounded transitive
// prerequisites, reopen/revocation state, and RFC 8785 closure_digest for one
// parent capability in input (ADR-0005 INV-0005-01 and INV-0005-02).
func ResolveParentCapabilityEvidence(
	input CapabilityGraphInput,
	targetParent CapabilityGraphRepoIssueRef,
	opts CapabilityGraphEvidenceOptions,
) CapabilityGraphParentEvidence {
	target := targetParent.Normalized()
	out := CapabilityGraphParentEvidence{
		Project: strings.TrimSpace(input.Project),
		Parent:  target,
	}

	addGap := func(g CapabilityGraphGap) {
		out.Gaps = appendUniqueCapabilityGraphGap(out.Gaps, g)
	}

	if err := ValidateCapabilityGraphPolicy(input.Policy); err != nil {
		addGap(CapabilityGraphGap{
			Code:           CapabilityGraphGapAuthorityUnproved,
			Scope:          "policy",
			Repository:     target.Repository,
			Issue:          target.Number,
			Message:        err.Error(),
			RecoveryAction: "Fix capability_graph policy bounds and permitted sources before evaluating.",
		})
		out.ClosureDigest = ComputeClosureDigest(out)
		return out
	}

	allowedRepos := allowedRepositorySet(input)
	allowedBranches := allowedTargetBranchSet(input.Policy)
	allowedEdges := allowedEdgeSourceSet(input.Policy)

	if !target.Valid() {
		addGap(CapabilityGraphGap{
			Code:           CapabilityGraphGapAuthorityUnproved,
			Scope:          "parent",
			Repository:     target.Repository,
			Issue:          target.Number,
			Message:        "parent capability reference must have a valid owner/repo slug and positive issue number",
			RecoveryAction: "Supply a repository-qualified parent issue reference.",
		})
		out.ClosureDigest = ComputeClosureDigest(out)
		return out
	}
	if len(allowedRepos) > 0 && !allowedRepos[target.Repository] {
		addGap(CapabilityGraphGap{
			Code:           CapabilityGraphGapAuthorityUnproved,
			Scope:          "parent",
			Repository:     target.Repository,
			Issue:          target.Number,
			Message:        fmt.Sprintf("parent repository %q is outside permitted project repositories", target.Repository),
			RecoveryAction: "Restrict capability reconciliation to policy-permitted project repositories.",
		})
		out.ClosureDigest = ComputeClosureDigest(out)
		return out
	}

	// Index issues and PRs by normalized repository-qualified identity so
	// evaluation is strictly invariant to input slice ordering.
	issueByRef := make(map[CapabilityGraphRepoIssueRef]CapabilityGraphIssueObservation, len(input.Issues))
	var missingRepoIssues []CapabilityGraphIssueObservation
	for _, iss := range input.Issues {
		ref, ok := normalizeIssueRefWithMode(iss.Repository, iss.Number, target.Repository, input.LiveMode)
		if !ok {
			missingRepoIssues = append(missingRepoIssues, iss)
			continue
		}
		if prev, exists := issueByRef[ref]; !exists || iss.UpdatedAt.After(prev.UpdatedAt) {
			issueByRef[ref] = iss
		}
	}

	prByRef := make(map[CapabilityGraphRepoIssueRef]CapabilityGraphPRObservation, len(input.PullRequests))
	for _, pr := range input.PullRequests {
		repo := strings.ToLower(strings.TrimSpace(pr.Repository))
		if repo == "" && !input.LiveMode {
			repo = strings.ToLower(strings.TrimSpace(pr.BaseRepoFullName))
		}
		ref := CapabilityGraphRepoIssueRef{Repository: repo, Number: pr.Number}
		if ref.Valid() {
			prByRef[ref] = pr
		}
	}

	parentObs, hasParent := issueByRef[target]
	if !hasParent {
		// Detect live-mode parent missing explicit Repository field.
		for _, bad := range missingRepoIssues {
			if bad.Number == target.Number {
				addGap(CapabilityGraphGap{
					Code:           CapabilityGraphGapAuthorityUnproved,
					Scope:          "parent",
					Repository:     target.Repository,
					Issue:          target.Number,
					Message:        "live-mode parent issue observation is missing explicit repository identity",
					RecoveryAction: "Populate repository on live-mode issue observations.",
				})
				out.ClosureDigest = ComputeClosureDigest(out)
				return out
			}
		}
		addGap(CapabilityGraphGap{
			Code:           CapabilityGraphGapSourceUnavailable,
			Scope:          "parent",
			Repository:     target.Repository,
			Issue:          target.Number,
			Source:         fmt.Sprintf("github/%s/issues/%d", target.Repository, target.Number),
			Message:        fmt.Sprintf("parent capability %s not present in observations", target),
			RecoveryAction: "Fetch the parent capability issue directly before evaluating.",
		})
		out.ClosureDigest = ComputeClosureDigest(out)
		return out
	}

	if parentObs.LookupFailed {
		addGap(CapabilityGraphGap{
			Code:           CapabilityGraphGapSourceUnavailable,
			Scope:          "parent",
			Repository:     target.Repository,
			Issue:          target.Number,
			Source:         fmt.Sprintf("github/%s/issues/%d", target.Repository, target.Number),
			Message:        fmt.Sprintf("parent capability lookup failed: %s", nonEmptyOrDefault(parentObs.LookupError, "lookup_failed")),
			RecoveryAction: "Retry direct lookup of the parent capability issue.",
		})
		out.ClosureDigest = ComputeClosureDigest(out)
		return out
	}

	if !isCapabilityGraphTrustedActor(parentObs.AuthorAssociation, input.LiveMode) {
		out.IgnoredUntrustedEvidence++
		addGap(CapabilityGraphGap{
			Code:           CapabilityGraphGapAuthorityUnproved,
			Scope:          "parent",
			Repository:     target.Repository,
			Issue:          target.Number,
			Message:        fmt.Sprintf("parent capability %s author_association %q is not a trusted OWNER/MEMBER/COLLABORATOR actor", target, parentObs.AuthorAssociation),
			RecoveryAction: "Only accept parent capability declarations from trusted repository actors.",
		})
		out.ClosureDigest = ComputeClosureDigest(out)
		return out
	}

	parentComments, commentGaps := collectIssueComments(parentObs, "parent", target, input.Policy)
	for _, g := range commentGaps {
		addGap(g)
	}

	combinedParentIssue := parentObs.Issue
	combinedParentIssue.Comments = filterTrustedComments(parentComments, input.LiveMode)

	// Resolve approved spec and ADR digests for the parent capability.
	specDigest, specGap := resolveParentSpecDigest(parentObs, combinedParentIssue, target)
	if specGap != nil {
		addGap(*specGap)
	} else {
		out.SpecDigestSHA256 = specDigest
	}

	adrIDs, adrDigest, adrGap := resolveParentADRDigest(parentObs, combinedParentIssue, target, opts)
	out.ApprovedADRIDs = adrIDs
	if adrGap != nil {
		addGap(*adrGap)
	} else {
		out.ADRDigestSHA256 = adrDigest
	}

	// Detect parent reopen / proof revocation events.
	parentReports, untrustedParentReports := extractTrustedCompletenessReports(parentObs, parentComments, input.LiveMode)
	out.IgnoredUntrustedEvidence += untrustedParentReports
	if untrustedParentReports > 0 && len(parentReports) == 0 {
		addGap(CapabilityGraphGap{
			Code:           CapabilityGraphGapAuthorityUnproved,
			Scope:          "parent",
			Repository:     target.Repository,
			Issue:          target.Number,
			Message:        fmt.Sprintf("ignored %d untrusted completeness report comment(s) on %s", untrustedParentReports, target),
			RecoveryAction: "Only accept completeness reports authored by OWNER, MEMBER, or COLLABORATOR actors.",
		})
	}
	suspended, suspReason, untrustedRev := checkProofSuspension(parentObs, parentComments, target, parentReports, opts.Revocations, input.LiveMode)
	out.IgnoredUntrustedEvidence += untrustedRev
	if suspended {
		out.Suspended = true
		out.SuspensionReason = suspReason
		addGap(CapabilityGraphGap{
			Code:           CapabilityGraphGapRevisionUnproved,
			Scope:          "parent",
			Repository:     target.Repository,
			Issue:          target.Number,
			Message:        suspReason,
			RecoveryAction: "Revalidate capability evidence after trusted reopen or revocation event.",
		})
	}

	// Resolve trusted decomposition declarations (supporting comment page 2+).
	decompDecls, untrustedDecomp := extractTrustedJSONMarkers[capabilityGraphDecompositionDecl](parentObs, parentComments, "planfi-decomposition", input.LiveMode)
	out.IgnoredUntrustedEvidence += untrustedDecomp

	var activeDecomp *capabilityGraphDecompositionDecl
	if len(decompDecls) > 0 {
		latest := decompDecls[len(decompDecls)-1]
		if latest.CapabilityIssue == 0 || latest.CapabilityIssue == target.Number {
			activeDecomp = &latest
		} else {
			addGap(CapabilityGraphGap{
				Code:           CapabilityGraphGapAssociationAmbiguous,
				Scope:          "parent",
				Repository:     target.Repository,
				Issue:          target.Number,
				Message:        fmt.Sprintf("decomposition declaration targets #%d instead of #%d", latest.CapabilityIssue, target.Number),
				RecoveryAction: "Record a trusted decomposition targeting this parent capability.",
			})
		}
	} else if parentObs.Decomposition != nil {
		converted := capabilityGraphDecompositionDecl{
			CapabilityIssue: parentObs.Decomposition.CapabilityIssue,
		}
		for _, sl := range parentObs.Decomposition.Slices {
			converted.Slices = append(converted.Slices, capabilityGraphSliceDecl{
				Key:              sl.Key,
				ParentCapability: sl.ParentCapability,
			})
		}
		activeDecomp = &converted
	}

	if untrustedDecomp > 0 && activeDecomp == nil {
		addGap(CapabilityGraphGap{
			Code:           CapabilityGraphGapAuthorityUnproved,
			Scope:          "parent",
			Repository:     target.Repository,
			Issue:          target.Number,
			Message:        fmt.Sprintf("forged decomposition declaration(s) (%d) from untrusted actor rejected", untrustedDecomp),
			RecoveryAction: "Record decomposition declarations from an OWNER, MEMBER, or COLLABORATOR actor.",
		})
	}

	// Build declared slice map (key -> declaration) and materialized child list.
	declaredByKey := make(map[string]capabilityGraphSliceDecl)
	if activeDecomp != nil {
		for _, sl := range activeDecomp.Slices {
			key := strings.TrimSpace(sl.Key)
			if key == "" {
				key = strings.TrimSpace(sl.SliceKey)
			}
			if key == "" {
				continue
			}
			if _, dup := declaredByKey[key]; dup {
				addGap(CapabilityGraphGap{
					Code:           CapabilityGraphGapAssociationAmbiguous,
					Scope:          "slice",
					Repository:     target.Repository,
					Issue:          target.Number,
					SliceKey:       key,
					Message:        fmt.Sprintf("duplicate declared slice key %q in decomposition", key),
					RecoveryAction: "Deduplicate declared slice keys in the decomposition plan.",
				})
				continue
			}
			declaredByKey[key] = sl
		}
	}

	// Discover materialized child issues belonging to target parent.
	type materializedChild struct {
		ref      CapabilityGraphRepoIssueRef
		obs      CapabilityGraphIssueObservation
		sliceKey string
		role     string
		decl     capabilityGraphSliceDecl
		comments []Comment
		gaps     []CapabilityGraphGap
		trusted  bool
	}
	subIssueSet := make(map[int]bool, len(parentObs.SubIssues))
	for _, n := range parentObs.SubIssues {
		if n > 0 {
			subIssueSet[n] = true
		}
	}

	childrenByKey := make(map[string][]*materializedChild)
	childrenByRef := make(map[CapabilityGraphRepoIssueRef]*materializedChild)
	var allChildren []*materializedChild

	// Sort observed issues deterministically before matching children.
	sortedIssueRefs := make([]CapabilityGraphRepoIssueRef, 0, len(issueByRef))
	for ref := range issueByRef {
		sortedIssueRefs = append(sortedIssueRefs, ref)
	}
	sort.Slice(sortedIssueRefs, func(i, j int) bool {
		return CompareCapabilityGraphRepoIssueRef(sortedIssueRefs[i], sortedIssueRefs[j]) < 0
	})

	for _, ref := range sortedIssueRefs {
		if ref == target {
			continue
		}
		iss := issueByRef[ref]
		comments, cGaps := collectIssueComments(iss, "slice", ref, input.Policy)
		issTrusted := isCapabilityGraphTrustedActor(iss.AuthorAssociation, input.LiveMode)

		sliceDecls, untrustedSliceMarkers := extractTrustedJSONMarkers[capabilityGraphSliceDecl](iss, comments, "planfi-slice-meta", input.LiveMode)
		out.IgnoredUntrustedEvidence += untrustedSliceMarkers

		var sm *SliceMeta
		if issTrusted {
			combinedChild := iss.Issue
			combinedChild.Comments = filterTrustedComments(comments, input.LiveMode)
			sm = ResolveSliceMeta(combinedChild)
		}

		var decl capabilityGraphSliceDecl
		if len(sliceDecls) > 0 {
			decl = sliceDecls[len(sliceDecls)-1]
		}

		sliceKey := strings.TrimSpace(decl.SliceKey)
		if sliceKey == "" {
			sliceKey = strings.TrimSpace(decl.Key)
		}
		if sliceKey == "" && sm != nil {
			sliceKey = strings.TrimSpace(sm.SliceKey)
		}
		if sliceKey == "" && issTrusted {
			if m := sliceKeyMarkerRe.FindStringSubmatch(iss.Body); len(m) == 2 {
				sliceKey = strings.TrimSpace(m[1])
			}
		}

		parentMatch := false
		if ref.Repository == target.Repository && subIssueSet[ref.Number] {
			parentMatch = true
		}
		if sm != nil && sm.ParentCapability == target.Number && (ref.Repository == target.Repository || allowedRepos[ref.Repository]) {
			parentMatch = true
		}
		if decl.ParentCapability == target.Number && (ref.Repository == target.Repository || allowedRepos[ref.Repository]) {
			parentMatch = true
		}
		if sliceKey != "" {
			if _, declared := declaredByKey[sliceKey]; declared && (ref.Repository == target.Repository || allowedRepos[ref.Repository]) {
				parentMatch = true
			}
		}
		// Detect untrusted child issue attempting to masquerade as a child of target.
		if !parentMatch && !issTrusted {
			rawMeta := ResolveSliceMeta(iss.Issue)
			if rawMeta != nil && (rawMeta.ParentCapability == target.Number || (rawMeta.SliceKey != "" && declaredByKey[rawMeta.SliceKey].Key != "")) {
				parentMatch = true
			}
		}
		if !parentMatch {
			continue
		}

		role := CapabilityGraphSliceRoleRequired
		if (sm != nil && sm.IsCorrective) || decl.IsCorrective || strings.EqualFold(strings.TrimSpace(decl.Role), CapabilityGraphSliceRoleCorrective) {
			role = CapabilityGraphSliceRoleCorrective
		}
		if sliceKey == "" {
			sliceKey = fmt.Sprintf("%s#%d", ref.Repository, ref.Number)
		}

		mc := &materializedChild{
			ref:      ref,
			obs:      iss,
			sliceKey: sliceKey,
			role:     role,
			decl:     decl,
			comments: comments,
			gaps:     cGaps,
			trusted:  issTrusted,
		}
		if untrustedSliceMarkers > 0 && !issTrusted {
			mc.gaps = appendUniqueCapabilityGraphGap(mc.gaps, CapabilityGraphGap{
				Code:           CapabilityGraphGapAuthorityUnproved,
				Scope:          "slice",
				Repository:     ref.Repository,
				Issue:          ref.Number,
				SliceKey:       sliceKey,
				Message:        fmt.Sprintf("untrusted slice declaration on %s rejected", ref),
				RecoveryAction: "Ensure child slice declarations come from OWNER, MEMBER, or COLLABORATOR actors.",
			})
		}
		childrenByKey[sliceKey] = append(childrenByKey[sliceKey], mc)
		childrenByRef[ref] = mc
		allChildren = append(allChildren, mc)
	}

	// Check for missing sub_issues declared directly on parent.
	for _, subNum := range parentObs.SubIssues {
		if subNum <= 0 {
			continue
		}
		ref := CapabilityGraphRepoIssueRef{Repository: target.Repository, Number: subNum}
		if _, ok := childrenByRef[ref]; !ok {
			// Check if it was rejected for missing repository in live mode.
			missingLiveRepo := false
			for _, bad := range missingRepoIssues {
				if bad.Number == subNum {
					missingLiveRepo = true
					break
				}
			}
			if missingLiveRepo {
				addGap(CapabilityGraphGap{
					Code:           CapabilityGraphGapAuthorityUnproved,
					Scope:          "slice",
					Repository:     ref.Repository,
					Issue:          ref.Number,
					Message:        fmt.Sprintf("live-mode child issue #%d is missing explicit repository identity", subNum),
					RecoveryAction: "Populate repository on live-mode child issue observations.",
				})
			} else {
				addGap(CapabilityGraphGap{
					Code:           CapabilityGraphGapChildMissing,
					Scope:          "slice",
					Repository:     ref.Repository,
					Issue:          ref.Number,
					Source:         fmt.Sprintf("github/%s/issues/%d", ref.Repository, ref.Number),
					Message:        fmt.Sprintf("declared child issue %s is missing from observations", ref),
					RecoveryAction: "Fetch the missing child issue directly before evaluating.",
				})
			}
		}
	}

	// Reconcile declared slice keys against materialized children.
	declaredKeysSorted := make([]string, 0, len(declaredByKey))
	for k := range declaredByKey {
		declaredKeysSorted = append(declaredKeysSorted, k)
	}
	sort.Strings(declaredKeysSorted)

	evaluatedKeys := make(map[string]bool)
	for _, key := range declaredKeysSorted {
		evaluatedKeys[key] = true
		decl := declaredByKey[key]
		matches := childrenByKey[key]
		if len(matches) == 0 {
			out.DeclaredRequiredCount++
			g := CapabilityGraphGap{
				Code:           CapabilityGraphGapChildMissing,
				Scope:          "slice",
				Repository:     target.Repository,
				Issue:          target.Number,
				SliceKey:       key,
				Message:        fmt.Sprintf("declared slice key %q has no materialized child issue", key),
				RecoveryAction: "Materialize or fetch the missing child slice issue.",
			}
			out.Slices = append(out.Slices, CapabilityGraphSliceEvidence{
				SliceKey: key,
				Issue:    CapabilityGraphRepoIssueRef{Repository: target.Repository, Number: 0},
				Role:     resolveSliceRole(decl, opts.SliceRequirements[key]),
				Merged:   false,
				Gaps:     []CapabilityGraphGap{g},
			})
			addGap(g)
			continue
		}
		if len(matches) > 1 {
			out.DeclaredRequiredCount++
			nums := make([]string, 0, len(matches))
			for _, m := range matches {
				nums = append(nums, m.ref.String())
			}
			g := CapabilityGraphGap{
				Code:           CapabilityGraphGapAssociationAmbiguous,
				Scope:          "slice",
				Repository:     target.Repository,
				Issue:          matches[0].ref.Number,
				SliceKey:       key,
				Message:        fmt.Sprintf("ambiguous slice substitution: multiple child issues (%s) claim slice key %q", strings.Join(nums, ", "), key),
				RecoveryAction: "Resolve duplicate slice_key ownership so exactly one child issue owns the slice.",
			}
			out.Slices = append(out.Slices, CapabilityGraphSliceEvidence{
				SliceKey: key,
				Issue:    matches[0].ref,
				Role:     resolveSliceRole(decl, opts.SliceRequirements[key]),
				Merged:   false,
				Gaps:     []CapabilityGraphGap{g},
			})
			addGap(g)
			continue
		}
		mc := matches[0]
		req := mergeSliceRequirement(decl, mc.decl, opts.SliceRequirements[key])
		if req.Role != "" {
			mc.role = req.Role
		}
		ev := evaluateChildSliceEvidence(input, mc.obs, mc.ref, key, mc.role, mc.trusted, mc.gaps, req, allowedRepos, allowedBranches, allowedEdges, prByRef, &out.IgnoredUntrustedEvidence)
		out.Slices = append(out.Slices, ev)
		if mc.role == CapabilityGraphSliceRoleCorrective {
			out.DeclaredCorrectiveCount++
			if ev.Merged {
				out.ProvedCorrectiveMergedCount++
			}
		} else {
			out.DeclaredRequiredCount++
			if ev.Merged {
				out.ProvedMergedCount++
			}
		}
		for _, g := range ev.Gaps {
			addGap(g)
		}
	}

	// Evaluate materialized child slices not listed in declaredByKey (e.g.,
	// corrective slices or capabilities using sub_issues without decomposition).
	var extraKeys []string
	for k := range childrenByKey {
		if !evaluatedKeys[k] {
			extraKeys = append(extraKeys, k)
		}
	}
	sort.Strings(extraKeys)
	for _, key := range extraKeys {
		matches := childrenByKey[key]
		if len(matches) > 1 {
			nums := make([]string, 0, len(matches))
			for _, m := range matches {
				nums = append(nums, m.ref.String())
			}
			g := CapabilityGraphGap{
				Code:           CapabilityGraphGapAssociationAmbiguous,
				Scope:          "slice",
				Repository:     target.Repository,
				Issue:          matches[0].ref.Number,
				SliceKey:       key,
				Message:        fmt.Sprintf("ambiguous slice substitution: multiple child issues (%s) claim slice key %q", strings.Join(nums, ", "), key),
				RecoveryAction: "Resolve duplicate slice_key ownership so exactly one child issue owns the slice.",
			}
			if matches[0].role == CapabilityGraphSliceRoleCorrective {
				out.DeclaredCorrectiveCount++
			} else {
				out.DeclaredRequiredCount++
			}
			out.Slices = append(out.Slices, CapabilityGraphSliceEvidence{
				SliceKey: key,
				Issue:    matches[0].ref,
				Role:     matches[0].role,
				Merged:   false,
				Gaps:     []CapabilityGraphGap{g},
			})
			addGap(g)
			continue
		}
		mc := matches[0]
		req := mergeSliceRequirement(capabilityGraphSliceDecl{}, mc.decl, opts.SliceRequirements[key])
		if req.Role != "" {
			mc.role = req.Role
		}
		ev := evaluateChildSliceEvidence(input, mc.obs, mc.ref, key, mc.role, mc.trusted, mc.gaps, req, allowedRepos, allowedBranches, allowedEdges, prByRef, &out.IgnoredUntrustedEvidence)
		out.Slices = append(out.Slices, ev)
		if mc.role == CapabilityGraphSliceRoleCorrective {
			out.DeclaredCorrectiveCount++
			if ev.Merged {
				out.ProvedCorrectiveMergedCount++
			}
		} else {
			out.DeclaredRequiredCount++
			if ev.Merged {
				out.ProvedMergedCount++
			}
		}
		for _, g := range ev.Gaps {
			addGap(g)
		}
	}

	sort.Slice(out.Slices, func(i, j int) bool {
		if out.Slices[i].SliceKey != out.Slices[j].SliceKey {
			return out.Slices[i].SliceKey < out.Slices[j].SliceKey
		}
		if c := CompareCapabilityGraphRepoIssueRef(out.Slices[i].Issue, out.Slices[j].Issue); c != 0 {
			return c < 0
		}
		return out.Slices[i].Role < out.Slices[j].Role
	})

	// Expand and verify transitive prerequisites bounded by MaxGraphDepth and MaxGraphNodes.
	prereqEv, prereqGaps, prereqUntrusted := resolveTransitivePrerequisites(
		input, target, parentObs, combinedParentIssue, issueByRef, prByRef, allowedRepos, allowedBranches, allowedEdges, opts,
	)
	out.Prerequisites = prereqEv
	out.IgnoredUntrustedEvidence += prereqUntrusted
	for _, g := range prereqGaps {
		addGap(g)
	}
	allPrereqsOK := len(prereqGaps) == 0
	for _, p := range prereqEv {
		if !p.Verified || len(p.Gaps) > 0 {
			allPrereqsOK = false
			for _, g := range p.Gaps {
				addGap(g)
			}
		}
	}
	out.AllPrerequisitesVerified = allPrereqsOK

	totalDeclared := out.DeclaredRequiredCount + out.DeclaredCorrectiveCount
	allSlicesMerged := totalDeclared > 0 &&
		out.ProvedMergedCount == out.DeclaredRequiredCount &&
		out.ProvedCorrectiveMergedCount == out.DeclaredCorrectiveCount

	out.ClosureProved = !out.Suspended &&
		len(out.Gaps) == 0 &&
		allSlicesMerged &&
		out.AllPrerequisitesVerified &&
		sha256Hex64Re.MatchString(out.SpecDigestSHA256) &&
		sha256Hex64Re.MatchString(out.ADRDigestSHA256)

	out.ClosureDigest = ComputeClosureDigest(out)
	return out
}

func resolveSliceRole(decl capabilityGraphSliceDecl, req CapabilityGraphSliceRequirement) string {
	if strings.EqualFold(strings.TrimSpace(req.Role), CapabilityGraphSliceRoleCorrective) ||
		strings.EqualFold(strings.TrimSpace(decl.Role), CapabilityGraphSliceRoleCorrective) ||
		decl.IsCorrective {
		return CapabilityGraphSliceRoleCorrective
	}
	return CapabilityGraphSliceRoleRequired
}

func mergeSliceRequirement(planDecl, issueDecl capabilityGraphSliceDecl, optReq CapabilityGraphSliceRequirement) CapabilityGraphSliceRequirement {
	out := CapabilityGraphSliceRequirement{
		TargetBranch:    strings.TrimSpace(planDecl.TargetBranch),
		RequiredPRCount: planDecl.RequiredPRCount,
		RequiredPRs:     append([]CapabilityGraphPRTarget(nil), planDecl.RequiredPRs...),
		Role:            strings.TrimSpace(planDecl.Role),
	}
	if out.TargetBranch == "" {
		out.TargetBranch = strings.TrimSpace(issueDecl.TargetBranch)
	}
	if issueDecl.RequiredPRCount > out.RequiredPRCount {
		out.RequiredPRCount = issueDecl.RequiredPRCount
	}
	if len(out.RequiredPRs) == 0 && len(issueDecl.RequiredPRs) > 0 {
		out.RequiredPRs = append([]CapabilityGraphPRTarget(nil), issueDecl.RequiredPRs...)
	}
	if out.Role == "" {
		if issueDecl.IsCorrective || strings.EqualFold(strings.TrimSpace(issueDecl.Role), CapabilityGraphSliceRoleCorrective) {
			out.Role = CapabilityGraphSliceRoleCorrective
		}
	}
	if strings.TrimSpace(optReq.TargetBranch) != "" {
		out.TargetBranch = strings.TrimSpace(optReq.TargetBranch)
	}
	if optReq.RequiredPRCount > out.RequiredPRCount {
		out.RequiredPRCount = optReq.RequiredPRCount
	}
	if len(optReq.RequiredPRs) > 0 {
		out.RequiredPRs = append([]CapabilityGraphPRTarget(nil), optReq.RequiredPRs...)
	}
	if strings.TrimSpace(optReq.Role) != "" {
		out.Role = strings.TrimSpace(optReq.Role)
	}
	if len(out.RequiredPRs) > out.RequiredPRCount {
		out.RequiredPRCount = len(out.RequiredPRs)
	}
	if out.RequiredPRCount <= 0 {
		out.RequiredPRCount = 1
	}
	return out
}

func evaluateChildSliceEvidence(
	input CapabilityGraphInput,
	childObs CapabilityGraphIssueObservation,
	childRef CapabilityGraphRepoIssueRef,
	sliceKey string,
	role string,
	childTrusted bool,
	initialGaps []CapabilityGraphGap,
	req CapabilityGraphSliceRequirement,
	allowedRepos map[string]bool,
	allowedBranches map[string]bool,
	allowedEdges map[string]bool,
	prByRef map[CapabilityGraphRepoIssueRef]CapabilityGraphPRObservation,
	ignoredUntrusted *int,
) CapabilityGraphSliceEvidence {
	ev := CapabilityGraphSliceEvidence{
		SliceKey:   sliceKey,
		Issue:      childRef,
		Role:       role,
		IssueState: strings.ToLower(strings.TrimSpace(childObs.State)),
	}
	addGap := func(g CapabilityGraphGap) {
		ev.Gaps = appendUniqueCapabilityGraphGap(ev.Gaps, g)
	}
	for _, g := range initialGaps {
		addGap(g)
	}

	if childObs.LookupFailed {
		addGap(CapabilityGraphGap{
			Code:           CapabilityGraphGapSourceUnavailable,
			Scope:          "slice",
			Repository:     childRef.Repository,
			Issue:          childRef.Number,
			SliceKey:       sliceKey,
			Source:         fmt.Sprintf("github/%s/issues/%d", childRef.Repository, childRef.Number),
			Message:        fmt.Sprintf("child slice lookup failed: %s", nonEmptyOrDefault(childObs.LookupError, "lookup_failed")),
			RecoveryAction: "Retry direct lookup of the child slice issue.",
		})
		return ev
	}

	if len(allowedRepos) > 0 && !allowedRepos[childRef.Repository] {
		addGap(CapabilityGraphGap{
			Code:           CapabilityGraphGapAuthorityUnproved,
			Scope:          "slice",
			Repository:     childRef.Repository,
			Issue:          childRef.Number,
			SliceKey:       sliceKey,
			Message:        fmt.Sprintf("child slice repository %q is outside policy allowed_repositories", childRef.Repository),
			RecoveryAction: "Move or restrict child slices to permitted project repositories.",
		})
		return ev
	}

	if !childTrusted {
		*ignoredUntrusted++
		addGap(CapabilityGraphGap{
			Code:           CapabilityGraphGapAuthorityUnproved,
			Scope:          "slice",
			Repository:     childRef.Repository,
			Issue:          childRef.Number,
			SliceKey:       sliceKey,
			Message:        fmt.Sprintf("child slice %s author_association %q is not a trusted OWNER/MEMBER/COLLABORATOR actor", childRef, childObs.AuthorAssociation),
			RecoveryAction: "Only accept child slice declarations from trusted repository actors.",
		})
		return ev
	}

	if childObs.AssociationTruncated || (input.Policy.MaxAssociationPages > 0 && childObs.AssociationPagesRead > input.Policy.MaxAssociationPages) {
		addGap(CapabilityGraphGap{
			Code:           CapabilityGraphGapSourceUnavailable,
			Scope:          "slice",
			Repository:     childRef.Repository,
			Issue:          childRef.Number,
			SliceKey:       sliceKey,
			Source:         fmt.Sprintf("github/%s/issues/%d/associations", childRef.Repository, childRef.Number),
			Message:        fmt.Sprintf("association pagination truncated or exceeded max_association_pages (%d)", input.Policy.MaxAssociationPages),
			RecoveryAction: "Complete association pagination within policy bounds before evaluating.",
		})
	}

	// Gather candidate edges: explicit childObs.Edges plus any PR with an explicit
	// ClosingRefs entry targeting childRef.
	candidates := append([]CapabilityGraphEdge(nil), childObs.Edges...)
	explicitPRKeys := make(map[CapabilityGraphRepoIssueRef]bool, len(candidates))
	for _, e := range candidates {
		prRepo := strings.ToLower(strings.TrimSpace(e.PRRepository))
		if prRepo == "" && !input.LiveMode {
			prRepo = childRef.Repository
		}
		if prRepo != "" && e.PRNumber > 0 {
			explicitPRKeys[CapabilityGraphRepoIssueRef{Repository: prRepo, Number: e.PRNumber}] = true
		}
	}

	// Deterministic iteration over PRs for ClosingRefs discovery.
	sortedPRRefs := make([]CapabilityGraphRepoIssueRef, 0, len(prByRef))
	for ref := range prByRef {
		sortedPRRefs = append(sortedPRRefs, ref)
	}
	sort.Slice(sortedPRRefs, func(i, j int) bool {
		return CompareCapabilityGraphRepoIssueRef(sortedPRRefs[i], sortedPRRefs[j]) < 0
	})
	for _, prRef := range sortedPRRefs {
		if explicitPRKeys[prRef] {
			continue
		}
		prObs := prByRef[prRef]
		for _, cr := range prObs.ClosingRefs {
			crRepo := strings.ToLower(strings.TrimSpace(cr.Repository))
			if crRepo == "" && !input.LiveMode {
				crRepo = prRef.Repository
			}
			if cr.Issue == childRef.Number && crRepo == childRef.Repository {
				candidates = append(candidates, CapabilityGraphEdge{
					Source:            CapabilityGraphEdgeSourceClosingIssueRelation,
					Issue:             childRef,
					PRRepository:      prRef.Repository,
					PRNumber:          prObs.Number,
					Author:            prObs.Author,
					AuthorAssociation: prObs.AuthorAssociation,
					SliceKey:          sliceKey,
				})
				explicitPRKeys[prRef] = true
				break
			}
		}
	}

	// Sort candidate edges deterministically so evaluation is independent of input order.
	sort.Slice(candidates, func(i, j int) bool {
		ri := strings.ToLower(strings.TrimSpace(candidates[i].PRRepository))
		rj := strings.ToLower(strings.TrimSpace(candidates[j].PRRepository))
		if ri != rj {
			return ri < rj
		}
		if candidates[i].PRNumber != candidates[j].PRNumber {
			return candidates[i].PRNumber < candidates[j].PRNumber
		}
		return candidates[i].Source < candidates[j].Source
	})

	provedByPR := make(map[CapabilityGraphRepoIssueRef]CapabilityGraphDeclaredPRRef)
	openPRSet := make(map[int]bool)
	var rejectedEdgeGaps []CapabilityGraphGap

	for _, edge := range candidates {
		proved, openPRNum, edgeGap := validateCandidateMergeEdge(
			input, childRef, sliceKey, edge, req, allowedRepos, allowedBranches, allowedEdges, prByRef, ignoredUntrusted,
		)
		if proved != nil {
			prRef := CapabilityGraphRepoIssueRef{Repository: proved.Repository, Number: proved.Number}
			provedByPR[prRef] = *proved
		} else if openPRNum > 0 {
			openPRSet[openPRNum] = true
		} else if edgeGap != nil {
			rejectedEdgeGaps = appendUniqueCapabilityGraphGap(rejectedEdgeGaps, *edgeGap)
		}
	}

	provedPRs := make([]CapabilityGraphDeclaredPRRef, 0, len(provedByPR))
	for _, p := range provedByPR {
		provedPRs = append(provedPRs, p)
	}
	sort.Slice(provedPRs, func(i, j int) bool {
		if provedPRs[i].Repository != provedPRs[j].Repository {
			return provedPRs[i].Repository < provedPRs[j].Repository
		}
		if provedPRs[i].Number != provedPRs[j].Number {
			return provedPRs[i].Number < provedPRs[j].Number
		}
		return provedPRs[i].MergeSHA < provedPRs[j].MergeSHA
	})
	ev.ProvedPRs = provedPRs

	openPRs := make([]int, 0, len(openPRSet))
	for n := range openPRSet {
		openPRs = append(openPRs, n)
	}
	sort.Ints(openPRs)
	ev.OpenPRs = openPRs

	// Verify multi-PR slice requirements: slice counts once ONLY after ALL required
	// PRs are proved merged.
	allRequiredPRsProved, missingTargetMsg := satisfyRequiredPRTargets(provedPRs, req)
	if allRequiredPRsProved && len(ev.Gaps) == 0 {
		ev.Merged = true
		return ev
	}

	// If not yet completely merged, determine whether this is a known outstanding
	// merge (authenticated open PR) vs a coverage/authority/revision gap.
	hasCoverageGap := false
	for _, g := range rejectedEdgeGaps {
		if g.Code == CapabilityGraphGapSourceUnavailable ||
			g.Code == CapabilityGraphGapCommentPageUnreadable ||
			g.Code == CapabilityGraphGapAssociationAmbiguous {
			hasCoverageGap = true
			break
		}
	}
	needCount := req.RequiredPRCount
	if len(req.RequiredPRs) > needCount {
		needCount = len(req.RequiredPRs)
	}
	if needCount <= 0 {
		needCount = 1
	}
	if len(openPRs) > 0 && !hasCoverageGap && len(provedPRs)+len(openPRs) >= needCount {
		ev.KnownOutstandingMerge = true
		return ev
	}

	for _, g := range rejectedEdgeGaps {
		addGap(g)
	}

	// Check for unlinked PRs that merely mention the child issue incidentally
	// (title, body prose, branch name) or fork/lookalike PRs not indexed in prByRef.
	if len(provedPRs) == 0 && len(openPRs) == 0 && len(ev.Gaps) == 0 {
		if incidentalGap := detectIncidentalOrUntrustedPRMention(input, childRef, sliceKey, allowedRepos); incidentalGap != nil {
			addGap(*incidentalGap)
		}
	}

	if len(ev.Gaps) == 0 {
		if len(provedPRs) > 0 && !allRequiredPRsProved {
			if len(openPRs) > 0 {
				ev.KnownOutstandingMerge = true
			} else {
				addGap(CapabilityGraphGap{
					Code:           CapabilityGraphGapRevisionUnproved,
					Scope:          "slice",
					Repository:     childRef.Repository,
					Issue:          childRef.Number,
					SliceKey:       sliceKey,
					Message:        missingTargetMsg,
					RecoveryAction: "Merge and verify all required PRs declared for this multi-PR slice.",
				})
			}
		} else if !isOpen(childObs.State) {
			addGap(CapabilityGraphGap{
				Code:           CapabilityGraphGapRevisionUnproved,
				Scope:          "slice",
				Repository:     childRef.Repository,
				Issue:          childRef.Number,
				SliceKey:       sliceKey,
				Message:        fmt.Sprintf("closed child issue %s has no qualifying merged PR", childRef),
				RecoveryAction: "Link a qualifying merged base-repo PR on the target branch or reopen the slice.",
			})
		}
	}

	return ev
}

func validateCandidateMergeEdge(
	input CapabilityGraphInput,
	childRef CapabilityGraphRepoIssueRef,
	sliceKey string,
	edge CapabilityGraphEdge,
	req CapabilityGraphSliceRequirement,
	allowedRepos map[string]bool,
	allowedBranches map[string]bool,
	allowedEdges map[string]bool,
	prByRef map[CapabilityGraphRepoIssueRef]CapabilityGraphPRObservation,
	ignoredUntrusted *int,
) (proved *CapabilityGraphDeclaredPRRef, openPRNum int, gap *CapabilityGraphGap) {
	source := strings.TrimSpace(edge.Source)
	if !IsValidCapabilityGraphEdgeSource(source) || !allowedEdges[source] {
		return nil, 0, &CapabilityGraphGap{
			Code:           CapabilityGraphGapAuthorityUnproved,
			Scope:          "slice",
			Repository:     childRef.Repository,
			Issue:          childRef.Number,
			SliceKey:       sliceKey,
			Source:         source,
			Message:        fmt.Sprintf("edge source %q is not permitted by capability_graph policy", edge.Source),
			RecoveryAction: "Use a policy-permitted v1 edge source (closing_issue_relation or factory_materialization_receipt).",
		}
	}

	// Verify edge targets this exact child issue and slice key.
	if edge.Issue.Number > 0 || strings.TrimSpace(edge.Issue.Repository) != "" {
		edgeIssueRef, ok := normalizeIssueRefWithMode(edge.Issue.Repository, edge.Issue.Number, childRef.Repository, input.LiveMode)
		if !ok || edgeIssueRef != childRef {
			return nil, 0, &CapabilityGraphGap{
				Code:           CapabilityGraphGapAssociationAmbiguous,
				Scope:          "slice",
				Repository:     childRef.Repository,
				Issue:          childRef.Number,
				SliceKey:       sliceKey,
				Source:         source,
				Message:        fmt.Sprintf("edge issue target %s disagrees with child slice %s", edgeIssueRef, childRef),
				RecoveryAction: "Repair the edge so it references the exact repository-qualified child issue.",
			}
		}
	}
	if es := strings.TrimSpace(edge.SliceKey); es != "" && sliceKey != "" && es != sliceKey {
		return nil, 0, &CapabilityGraphGap{
			Code:           CapabilityGraphGapAssociationAmbiguous,
			Scope:          "slice",
			Repository:     childRef.Repository,
			Issue:          childRef.Number,
			SliceKey:       sliceKey,
			Source:         source,
			Message:        fmt.Sprintf("edge slice_key %q disagrees with child slice_key %q", es, sliceKey),
			RecoveryAction: "Repair the ambiguous slice_key substitution before retrying.",
		}
	}

	if !isCapabilityGraphTrustedActor(edge.AuthorAssociation, input.LiveMode) {
		*ignoredUntrusted++
		return nil, 0, &CapabilityGraphGap{
			Code:           CapabilityGraphGapAuthorityUnproved,
			Scope:          "slice",
			Repository:     childRef.Repository,
			Issue:          childRef.Number,
			SliceKey:       sliceKey,
			Source:         source,
			Message:        fmt.Sprintf("edge author_association %q is not a trusted OWNER/MEMBER/COLLABORATOR actor", edge.AuthorAssociation),
			RecoveryAction: "Only accept merge edges attributed to trusted repository actors.",
		}
	}

	prRef, ok := normalizeIssueRefWithMode(edge.PRRepository, edge.PRNumber, childRef.Repository, input.LiveMode)
	if !ok {
		return nil, 0, &CapabilityGraphGap{
			Code:           CapabilityGraphGapAuthorityUnproved,
			Scope:          "slice",
			Repository:     childRef.Repository,
			Issue:          childRef.Number,
			SliceKey:       sliceKey,
			Source:         source,
			Message:        fmt.Sprintf("edge PR reference (repo=%q, number=%d) is invalid or missing live-mode repository identity", edge.PRRepository, edge.PRNumber),
			RecoveryAction: "Populate explicit repository and positive PR number on merge edges.",
		}
	}

	if len(allowedRepos) > 0 && !allowedRepos[prRef.Repository] {
		*ignoredUntrusted++
		return nil, 0, &CapabilityGraphGap{
			Code:           CapabilityGraphGapAuthorityUnproved,
			Scope:          "slice",
			Repository:     childRef.Repository,
			Issue:          childRef.Number,
			SliceKey:       sliceKey,
			Source:         fmt.Sprintf("github/%s/pull/%d", prRef.Repository, prRef.Number),
			Message:        fmt.Sprintf("PR repository %q is a lookalike or out-of-policy repository", prRef.Repository),
			RecoveryAction: "Reject PRs outside policy allowed_repositories.",
		}
	}

	// Unless the slice explicitly declares cross-repo RequiredPRs targeting prRef.Repository,
	// enforce that PR repository matches the child slice repository (rejecting cross-repo lookalikes).
	if prRef.Repository != childRef.Repository && !sliceAllowsPRRepository(req, prRef.Repository) {
		*ignoredUntrusted++
		return nil, 0, &CapabilityGraphGap{
			Code:           CapabilityGraphGapAuthorityUnproved,
			Scope:          "slice",
			Repository:     childRef.Repository,
			Issue:          childRef.Number,
			SliceKey:       sliceKey,
			Source:         fmt.Sprintf("github/%s/pull/%d", prRef.Repository, prRef.Number),
			Message:        fmt.Sprintf("PR repository %q does not match slice repository %q", prRef.Repository, childRef.Repository),
			RecoveryAction: "Link a base-repo PR in the slice's declared repository.",
		}
	}

	prObs, found := prByRef[prRef]
	if !found || prObs.LookupFailed {
		msg := fmt.Sprintf("direct PR observation %s missing", prRef)
		if found && strings.TrimSpace(prObs.LookupError) != "" {
			msg = fmt.Sprintf("direct PR lookup for %s failed: %s", prRef, strings.TrimSpace(prObs.LookupError))
		}
		return nil, 0, &CapabilityGraphGap{
			Code:           CapabilityGraphGapSourceUnavailable,
			Scope:          "slice",
			Repository:     childRef.Repository,
			Issue:          childRef.Number,
			SliceKey:       sliceKey,
			Source:         fmt.Sprintf("github/%s/pull/%d", prRef.Repository, prRef.Number),
			Message:        msg,
			RecoveryAction: "Fetch the linked pull request directly before evaluating merge proof.",
		}
	}

	if prObs.Observation != nil && prObs.Observation.Complete != nil && !*prObs.Observation.Complete {
		return nil, 0, &CapabilityGraphGap{
			Code:           CapabilityGraphGapSourceUnavailable,
			Scope:          "slice",
			Repository:     childRef.Repository,
			Issue:          childRef.Number,
			SliceKey:       sliceKey,
			Source:         fmt.Sprintf("github/%s/pull/%d", prRef.Repository, prRef.Number),
			Message:        fmt.Sprintf("direct PR observation %s is incomplete", prRef),
			RecoveryAction: "Re-fetch complete PR metadata before evaluating merge proof.",
		}
	}

	// Enforce live-mode explicit Repository, BaseRepoFullName, HeadRepoFullName,
	// and AuthorAssociation even where legacy offline helpers accept empty values.
	prRepo := strings.ToLower(strings.TrimSpace(prObs.Repository))
	baseRepo := strings.ToLower(strings.TrimSpace(prObs.BaseRepoFullName))
	headRepo := strings.ToLower(strings.TrimSpace(prObs.HeadRepoFullName))
	if input.LiveMode {
		if prRepo == "" || baseRepo == "" || headRepo == "" {
			*ignoredUntrusted++
			return nil, 0, &CapabilityGraphGap{
				Code:           CapabilityGraphGapAuthorityUnproved,
				Scope:          "slice",
				Repository:     childRef.Repository,
				Issue:          childRef.Number,
				SliceKey:       sliceKey,
				Source:         fmt.Sprintf("github/%s/pull/%d", prRef.Repository, prRef.Number),
				Message:        fmt.Sprintf("live-mode PR %s missing explicit repository/base/head repo identity", prRef),
				RecoveryAction: "Populate repository, base_repo_full_name, and head_repo_full_name on live PR observations.",
			}
		}
	}

	if !isCapabilityGraphTrustedActor(prObs.AuthorAssociation, input.LiveMode) {
		*ignoredUntrusted++
		return nil, 0, &CapabilityGraphGap{
			Code:           CapabilityGraphGapAuthorityUnproved,
			Scope:          "slice",
			Repository:     childRef.Repository,
			Issue:          childRef.Number,
			SliceKey:       sliceKey,
			Source:         fmt.Sprintf("github/%s/pull/%d", prRef.Repository, prRef.Number),
			Message:        fmt.Sprintf("PR %s author_association %q is not a trusted OWNER/MEMBER/COLLABORATOR actor", prRef, prObs.AuthorAssociation),
			RecoveryAction: "Only accept PRs authored by trusted repository actors.",
		}
	}

	// Reuse isTrustedFactoryPR and ResolvePROwnership for fork/lookalike/conflict checks.
	if !isTrustedFactoryPR(prObs.PullRequest, prRef.Repository) ||
		(prRepo != "" && prRepo != prRef.Repository) ||
		(baseRepo != "" && baseRepo != prRef.Repository) ||
		(headRepo != "" && headRepo != prRef.Repository) {
		*ignoredUntrusted++
		return nil, 0, &CapabilityGraphGap{
			Code:           CapabilityGraphGapAuthorityUnproved,
			Scope:          "slice",
			Repository:     childRef.Repository,
			Issue:          childRef.Number,
			SliceKey:       sliceKey,
			Source:         fmt.Sprintf("github/%s/pull/%d", prRef.Repository, prRef.Number),
			Message:        fmt.Sprintf("PR %s failed base-repo/fork trust check (head=%q, base=%q, expected=%q)", prRef, prObs.HeadRepoFullName, prObs.BaseRepoFullName, prRef.Repository),
			RecoveryAction: "Reject fork or lookalike repository PRs; merge from the base repository.",
		}
	}

	own := ResolvePROwnership(prObs.PullRequest, prRef.Repository)
	if own.Fork || own.CrossRepo {
		*ignoredUntrusted++
		return nil, 0, &CapabilityGraphGap{
			Code:           CapabilityGraphGapAuthorityUnproved,
			Scope:          "slice",
			Repository:     childRef.Repository,
			Issue:          childRef.Number,
			SliceKey:       sliceKey,
			Source:         fmt.Sprintf("github/%s/pull/%d", prRef.Repository, prRef.Number),
			Message:        fmt.Sprintf("PR %s rejected as fork or cross-repo by ResolvePROwnership", prRef),
			RecoveryAction: "Merge from the authoritative base repository.",
		}
	}
	if own.Conflicting || own.ClosingRefsIncomplete || own.ClosingRefRepoUnknown {
		return nil, 0, &CapabilityGraphGap{
			Code:           CapabilityGraphGapAssociationAmbiguous,
			Scope:          "slice",
			Repository:     childRef.Repository,
			Issue:          childRef.Number,
			SliceKey:       sliceKey,
			Source:         fmt.Sprintf("github/%s/pull/%d", prRef.Repository, prRef.Number),
			Message:        fmt.Sprintf("PR %s has ambiguous or conflicting issue ownership (%s)", prRef, nonEmptyOrDefault(own.ConflictReason, "incomplete_closing_refs")),
			RecoveryAction: "Resolve conflicting closing references so the PR unambiguously maps to the child slice.",
		}
	}

	// Verify edge-specific issue linkage so incidental mentions supply zero credit.
	if source == CapabilityGraphEdgeSourceClosingIssueRelation {
		if !prHasAuthoritativeClosingRelation(prObs, childRef, prRef.Repository, own, input.LiveMode) {
			return nil, 0, &CapabilityGraphGap{
				Code:           CapabilityGraphGapAssociationAmbiguous,
				Scope:          "slice",
				Repository:     childRef.Repository,
				Issue:          childRef.Number,
				SliceKey:       sliceKey,
				Source:         fmt.Sprintf("github/%s/pull/%d", prRef.Repository, prRef.Number),
				Message:        fmt.Sprintf("PR %s lacks an authoritative closing-issue relation to %s", prRef, childRef),
				RecoveryAction: "Link the PR with an authoritative closing-issue relation or trusted factory materialization receipt.",
			}
		}
	} else if source == CapabilityGraphEdgeSourceFactoryMaterializationReceipt {
		// Reject a receipt pointing to a PR that explicitly closes a different issue.
		if len(prObs.ClosingRefs) > 0 && !prClosingRefsContains(prObs.ClosingRefs, childRef, prRef.Repository, input.LiveMode) {
			return nil, 0, &CapabilityGraphGap{
				Code:           CapabilityGraphGapAssociationAmbiguous,
				Scope:          "slice",
				Repository:     childRef.Repository,
				Issue:          childRef.Number,
				SliceKey:       sliceKey,
				Source:         fmt.Sprintf("github/%s/pull/%d", prRef.Repository, prRef.Number),
				Message:        fmt.Sprintf("PR %s closing_refs disagree with factory_materialization_receipt target %s", prRef, childRef),
				RecoveryAction: "Reconcile receipt and PR closing references to eliminate ambiguous substitution.",
			}
		}
	}

	// Validate declared/default target branch against policy.
	baseRef := strings.TrimSpace(prObs.BaseRef)
	expectedBranch := declaredTargetBranchForPR(req, prRef, prObs.DefaultBranch)
	if baseRef == "" || !allowedBranches[baseRef] || (expectedBranch != "" && baseRef != expectedBranch) {
		return nil, 0, &CapabilityGraphGap{
			Code:           CapabilityGraphGapRevisionUnproved,
			Scope:          "slice",
			Repository:     childRef.Repository,
			Issue:          childRef.Number,
			SliceKey:       sliceKey,
			Source:         fmt.Sprintf("github/%s/pull/%d", prRef.Repository, prRef.Number),
			Message:        fmt.Sprintf("PR %s base branch %q does not match declared/default allowed target branch %q", prRef, baseRef, expectedBranch),
			RecoveryAction: "Merge the PR into the declared or default target branch permitted by policy.",
		}
	}

	// Authenticated, fully observed open PR -> known outstanding merge (NOT a coverage gap).
	if isOpen(prObs.State) && !prObs.Merged {
		return nil, prObs.Number, nil
	}

	// Closed without merge -> unproved revision.
	if !prObs.Merged {
		return nil, 0, &CapabilityGraphGap{
			Code:           CapabilityGraphGapRevisionUnproved,
			Scope:          "slice",
			Repository:     childRef.Repository,
			Issue:          childRef.Number,
			SliceKey:       sliceKey,
			Source:         fmt.Sprintf("github/%s/pull/%d", prRef.Repository, prRef.Number),
			Message:        fmt.Sprintf("PR %s is closed with merged=false", prRef),
			RecoveryAction: "Merge a qualifying PR on the target branch to prove slice completion.",
		}
	}

	// Merged PR must supply a full 40-char hex merge commit SHA proved reachable
	// from the target branch.
	mergeSHA := strings.ToLower(strings.TrimSpace(prObs.MergeCommitSHA))
	if !authorityFullSHARe.MatchString(mergeSHA) {
		return nil, 0, &CapabilityGraphGap{
			Code:           CapabilityGraphGapRevisionUnproved,
			Scope:          "slice",
			Repository:     childRef.Repository,
			Issue:          childRef.Number,
			SliceKey:       sliceKey,
			Source:         fmt.Sprintf("github/%s/pull/%d", prRef.Repository, prRef.Number),
			Message:        fmt.Sprintf("PR %s missing valid full 40-hex merge_commit_sha (got %q)", prRef, prObs.MergeCommitSHA),
			RecoveryAction: "Fetch the full 40-character merge commit SHA and verify branch reachability.",
		}
	}
	if prObs.MergeCommitReachable == nil || !*prObs.MergeCommitReachable {
		return nil, 0, &CapabilityGraphGap{
			Code:           CapabilityGraphGapRevisionUnproved,
			Scope:          "slice",
			Repository:     childRef.Repository,
			Issue:          childRef.Number,
			SliceKey:       sliceKey,
			Source:         fmt.Sprintf("github/%s/pull/%d", prRef.Repository, prRef.Number),
			Message:        fmt.Sprintf("PR %s merge commit %s is not proved reachable from target branch %q", prRef, mergeSHA, baseRef),
			RecoveryAction: "Verify the merge commit is reachable from the target branch before crediting the slice.",
		}
	}

	return &CapabilityGraphDeclaredPRRef{
		Repository: prRef.Repository,
		Number:     prObs.Number,
		MergeSHA:   mergeSHA,
	}, 0, nil
}

func prClosingRefsContains(refs []ClosingIssueRef, childRef CapabilityGraphRepoIssueRef, prRepo string, liveMode bool) bool {
	for _, cr := range refs {
		if cr.Issue != childRef.Number {
			continue
		}
		crRepo := strings.ToLower(strings.TrimSpace(cr.Repository))
		if crRepo == "" {
			if liveMode {
				continue
			}
			crRepo = prRepo
		}
		if crRepo == childRef.Repository {
			return true
		}
	}
	return false
}

func prHasAuthoritativeClosingRelation(prObs CapabilityGraphPRObservation, childRef CapabilityGraphRepoIssueRef, prRepo string, own PROwnershipResolution, liveMode bool) bool {
	if prObs.ClosingRefs != nil {
		return prClosingRefsContains(prObs.ClosingRefs, childRef, prRepo, liveMode)
	}
	// When GraphQL ClosingRefs channel is absent, only accept explicit same-repo
	// closing keywords parsed by ResolvePROwnership (never branch-only or prose mentions).
	if prRepo != childRef.Repository {
		return false
	}
	if own.Source != PROwnershipSourceClosingRef {
		return false
	}
	for _, n := range own.Issues {
		if n == childRef.Number {
			return true
		}
	}
	return false
}

func sliceAllowsPRRepository(req CapabilityGraphSliceRequirement, prRepo string) bool {
	for _, t := range req.RequiredPRs {
		if strings.EqualFold(strings.TrimSpace(t.Repository), prRepo) {
			return true
		}
	}
	return false
}

func declaredTargetBranchForPR(req CapabilityGraphSliceRequirement, prRef CapabilityGraphRepoIssueRef, defaultBranch string) string {
	for _, t := range req.RequiredPRs {
		repoMatch := strings.TrimSpace(t.Repository) == "" || strings.EqualFold(strings.TrimSpace(t.Repository), prRef.Repository)
		numMatch := t.Number <= 0 || t.Number == prRef.Number
		if repoMatch && numMatch && strings.TrimSpace(t.TargetBranch) != "" {
			return strings.TrimSpace(t.TargetBranch)
		}
	}
	if strings.TrimSpace(req.TargetBranch) != "" {
		return strings.TrimSpace(req.TargetBranch)
	}
	return strings.TrimSpace(defaultBranch)
}

func satisfyRequiredPRTargets(proved []CapabilityGraphDeclaredPRRef, req CapabilityGraphSliceRequirement) (bool, string) {
	needCount := req.RequiredPRCount
	if len(req.RequiredPRs) > needCount {
		needCount = len(req.RequiredPRs)
	}
	if needCount <= 0 {
		needCount = 1
	}
	if len(proved) < needCount {
		return false, fmt.Sprintf("multi-PR slice proved %d/%d required PR(s)", len(proved), needCount)
	}
	if len(req.RequiredPRs) == 0 {
		return true, ""
	}
	// Match each required PR target to a distinct proved PR (greedy exact-number first).
	used := make([]bool, len(proved))
	orderedTargets := append([]CapabilityGraphPRTarget(nil), req.RequiredPRs...)
	sort.SliceStable(orderedTargets, func(i, j int) bool {
		return orderedTargets[i].Number > orderedTargets[j].Number
	})
	for _, tgt := range orderedTargets {
		matched := false
		for i, p := range proved {
			if used[i] {
				continue
			}
			if tgt.Number > 0 && p.Number != tgt.Number {
				continue
			}
			if r := strings.ToLower(strings.TrimSpace(tgt.Repository)); r != "" && p.Repository != r {
				continue
			}
			used[i] = true
			matched = true
			break
		}
		if !matched {
			return false, fmt.Sprintf("required PR target (repo=%q, number=%d) not proved merged", tgt.Repository, tgt.Number)
		}
	}
	return true, ""
}

func detectIncidentalOrUntrustedPRMention(
	input CapabilityGraphInput,
	childRef CapabilityGraphRepoIssueRef,
	sliceKey string,
	allowedRepos map[string]bool,
) *CapabilityGraphGap {
	token := fmt.Sprintf("#%d", childRef.Number)
	prs := append([]CapabilityGraphPRObservation(nil), input.PullRequests...)
	sort.Slice(prs, func(i, j int) bool {
		ri := strings.ToLower(strings.TrimSpace(prs[i].Repository))
		rj := strings.ToLower(strings.TrimSpace(prs[j].Repository))
		if ri != rj {
			return ri < rj
		}
		return prs[i].Number < prs[j].Number
	})
	for _, pr := range prs {
		mentionsIssue := containsIssueToken(pr.Body, childRef.Number) ||
			containsIssueToken(pr.Title, childRef.Number) ||
			containsBranchIssueToken(pr.HeadRef, childRef.Number) ||
			containsIntSlice(pr.LinkedIssues, childRef.Number) ||
			prClosingRefsContains(pr.ClosingRefs, childRef, strings.ToLower(strings.TrimSpace(pr.Repository)), false)
		if !mentionsIssue {
			continue
		}
		prRepo := strings.ToLower(strings.TrimSpace(pr.Repository))
		baseRepo := strings.ToLower(strings.TrimSpace(pr.BaseRepoFullName))
		headRepo := strings.ToLower(strings.TrimSpace(pr.HeadRepoFullName))

		// Classify fork, lookalike, or untrusted actor PRs as authority_unproved.
		if !isCapabilityGraphTrustedActor(pr.AuthorAssociation, input.LiveMode) ||
			(prRepo != "" && len(allowedRepos) > 0 && !allowedRepos[prRepo]) ||
			(baseRepo != "" && baseRepo != childRef.Repository) ||
			(headRepo != "" && headRepo != childRef.Repository) ||
			(input.LiveMode && (prRepo == "" || baseRepo == "" || headRepo == "")) {
			return &CapabilityGraphGap{
				Code:           CapabilityGraphGapAuthorityUnproved,
				Scope:          "slice",
				Repository:     childRef.Repository,
				Issue:          childRef.Number,
				SliceKey:       sliceKey,
				Source:         fmt.Sprintf("github/%s/pull/%d", nonEmptyOrDefault(prRepo, childRef.Repository), pr.Number),
				Message:        fmt.Sprintf("PR #%d referencing %s failed authority/fork/repository validation", pr.Number, token),
				RecoveryAction: "Reject untrusted, fork, or lookalike PRs; merge a trusted base-repo PR.",
			}
		}

		// Otherwise it is an incidental mention without a qualifying edge.
		return &CapabilityGraphGap{
			Code:           CapabilityGraphGapAssociationAmbiguous,
			Scope:          "slice",
			Repository:     childRef.Repository,
			Issue:          childRef.Number,
			SliceKey:       sliceKey,
			Source:         fmt.Sprintf("github/%s/pull/%d", nonEmptyOrDefault(prRepo, childRef.Repository), pr.Number),
			Message:        fmt.Sprintf("incidental PR #%d mention of %s supplies zero merge credit without a qualifying closing relation or materialization receipt", pr.Number, token),
			RecoveryAction: "Attach an authoritative closing_issue_relation or trusted factory_materialization_receipt.",
		}
	}
	return nil
}

func containsIssueToken(text string, issueNum int) bool {
	if text == "" || issueNum <= 0 {
		return false
	}
	for _, m := range issueNumTokenRe.FindAllStringSubmatch(text, -1) {
		if len(m) == 2 {
			if n, err := strconv.Atoi(m[1]); err == nil && n == issueNum {
				return true
			}
		}
	}
	return false
}

func containsBranchIssueToken(headRef string, issueNum int) bool {
	if headRef == "" || issueNum <= 0 {
		return false
	}
	for _, n := range extractOwnershipBranchIssues(headRef) {
		if n == issueNum {
			return true
		}
	}
	if m := branchNumRe.FindStringSubmatch(headRef); len(m) == 2 {
		if n, err := strconv.Atoi(m[1]); err == nil && n == issueNum {
			return true
		}
	}
	return false
}

func containsIntSlice(nums []int, target int) bool {
	for _, n := range nums {
		if n == target {
			return true
		}
	}
	return false
}

func filterTrustedComments(comments []Comment, liveMode bool) []Comment {
	out := make([]Comment, 0, len(comments))
	for _, c := range comments {
		if isCapabilityGraphTrustedActor(c.AuthorAssociation, liveMode) {
			out = append(out, c)
		}
	}
	return out
}

func resolveParentSpecDigest(obs CapabilityGraphIssueObservation, combined Issue, ref CapabilityGraphRepoIssueRef) (string, *CapabilityGraphGap) {
	raw := strings.ToLower(strings.TrimSpace(obs.SpecDigestSHA256))
	if raw != "" {
		if !sha256Hex64Re.MatchString(raw) {
			return "", &CapabilityGraphGap{
				Code:           CapabilityGraphGapRevisionUnproved,
				Scope:          "parent",
				Repository:     ref.Repository,
				Issue:          ref.Number,
				Message:        fmt.Sprintf("parent %s has invalid spec_digest_sha256 %q", ref, obs.SpecDigestSHA256),
				RecoveryAction: "Provide a valid 64-character lowercase SHA-256 spec digest.",
			}
		}
		return raw, nil
	}
	return ComputeSpecDigest(combined), nil
}

func resolveParentADRDigest(
	obs CapabilityGraphIssueObservation,
	combined Issue,
	ref CapabilityGraphRepoIssueRef,
	opts CapabilityGraphEvidenceOptions,
) ([]string, string, *CapabilityGraphGap) {
	meta := ResolveCapabilityMeta(combined)
	var rawIDs []string
	rawIDs = append(rawIDs, obs.ApprovedADRIDs...)
	if meta != nil {
		rawIDs = append(rawIDs, meta.ApprovedADRIDs...)
	}
	adrIDs := CanonicalizeADRIDs(rawIDs)

	rawDigest := strings.ToLower(strings.TrimSpace(obs.ADRDigestSHA256))
	if rawDigest != "" {
		if !sha256Hex64Re.MatchString(rawDigest) {
			return adrIDs, "", &CapabilityGraphGap{
				Code:           CapabilityGraphGapRevisionUnproved,
				Scope:          "parent",
				Repository:     ref.Repository,
				Issue:          ref.Number,
				Message:        fmt.Sprintf("parent %s has invalid adr_digest_sha256 %q", ref, obs.ADRDigestSHA256),
				RecoveryAction: "Provide a valid 64-character lowercase SHA-256 ADR digest.",
			}
		}
		return adrIDs, rawDigest, nil
	}

	if len(adrIDs) == 0 {
		return nil, EmptyADRDigestSHA256, nil
	}

	docs, missing, conflicts := ResolveADRDocuments(combined, adrIDs, ArchApprovalOptions{
		ADRRootDir:   opts.ADRRootDir,
		ADRDocuments: opts.ADRDocuments,
	})
	if len(missing) > 0 || len(conflicts) > 0 {
		return adrIDs, "", &CapabilityGraphGap{
			Code:           CapabilityGraphGapRevisionUnproved,
			Scope:          "parent",
			Repository:     ref.Repository,
			Issue:          ref.Number,
			Message:        fmt.Sprintf("cannot resolve approved ADR digest for %s (missing=%v conflicts=%v)", ref, missing, conflicts),
			RecoveryAction: "Provide authoritative ADR documents or pinned adr_digest_sha256.",
		}
	}
	digest, missDigest := ComputeADRDigest(adrIDs, docs)
	if len(missDigest) > 0 || !sha256Hex64Re.MatchString(digest) {
		return adrIDs, "", &CapabilityGraphGap{
			Code:           CapabilityGraphGapRevisionUnproved,
			Scope:          "parent",
			Repository:     ref.Repository,
			Issue:          ref.Number,
			Message:        fmt.Sprintf("failed to compute approved ADR digest for %s", ref),
			RecoveryAction: "Verify governed ADR documents are readable.",
		}
	}
	return adrIDs, digest, nil
}

func checkProofSuspension(
	obs CapabilityGraphIssueObservation,
	comments []Comment,
	ref CapabilityGraphRepoIssueRef,
	reports []observedCompletenessReport,
	explicitRevocations []CapabilityGraphProofRevocation,
	liveMode bool,
) (suspended bool, reason string, untrustedCount int) {
	// Determine latest trusted completeness report timestamp (if any).
	var latestReportAt time.Time
	var latestInvalidated bool
	if len(reports) > 0 {
		last := reports[len(reports)-1]
		latestInvalidated = last.report.Invalidated
		latestReportAt = last.report.VerifiedAt
		if latestReportAt.IsZero() {
			latestReportAt = last.createdAt
		}
	}

	// Determine latest trusted revalidation comment (standalone /resume command
	// or newer non-invalidated completeness report).
	var latestRevalidatedAt time.Time
	if !latestInvalidated && !latestReportAt.IsZero() {
		latestRevalidatedAt = latestReportAt
	}
	for _, c := range comments {
		if !isCapabilityGraphTrustedActor(c.AuthorAssociation, liveMode) {
			continue
		}
		if cmd, err := ParseOperatorResumeCommand(c.Body); err == nil && cmd.Issue == ref.Number {
			if c.CreatedAt.After(latestRevalidatedAt) {
				latestRevalidatedAt = c.CreatedAt
			}
		}
	}

	if latestInvalidated {
		return true, fmt.Sprintf("completeness report on %s is marked invalidated", ref), 0
	}

	// Check trusted reopened events on the issue.
	for _, ev := range obs.Events {
		if !strings.EqualFold(strings.TrimSpace(ev.Event), "reopened") {
			continue
		}
		if !isCapabilityGraphTrustedActor(ev.ActorAssociation, liveMode) {
			untrustedCount++
			continue
		}
		if latestRevalidatedAt.IsZero() || ev.CreatedAt.IsZero() || !ev.CreatedAt.Before(latestRevalidatedAt) {
			return true, fmt.Sprintf("trusted reopen event on %s suspends prior closure proof", ref), untrustedCount
		}
	}

	// Check trusted revocation comments on the issue.
	commentRevs, untrustedCommentRevs := extractTrustedProofRevocations(obs, comments, liveMode)
	untrustedCount += untrustedCommentRevs
	for _, rev := range commentRevs {
		if rev.Target.Number > 0 && rev.Target.Normalized() != ref {
			continue
		}
		if rev.RevalidatedAt != nil && rev.RevalidatedAt.After(rev.RevokedAt) {
			continue
		}
		if latestRevalidatedAt.IsZero() || rev.RevokedAt.IsZero() || !rev.RevokedAt.Before(latestRevalidatedAt) {
			return true, fmt.Sprintf("trusted proof revocation on %s: %s", ref, nonEmptyOrDefault(rev.Reason, "revoked")), untrustedCount
		}
	}

	// Check explicit revocations passed via options.
	for _, rev := range explicitRevocations {
		if rev.Target.Normalized() != ref {
			continue
		}
		if !isCapabilityGraphTrustedActor(rev.AuthorAssociation, liveMode) {
			untrustedCount++
			continue
		}
		if rev.RevalidatedAt != nil && rev.RevalidatedAt.After(rev.RevokedAt) {
			continue
		}
		if latestRevalidatedAt.IsZero() || rev.RevokedAt.IsZero() || !rev.RevokedAt.Before(latestRevalidatedAt) {
			return true, fmt.Sprintf("trusted proof revocation on %s: %s", ref, nonEmptyOrDefault(rev.Reason, "revoked")), untrustedCount
		}
	}

	return false, "", untrustedCount
}

func resolveTransitivePrerequisites(
	input CapabilityGraphInput,
	rootRef CapabilityGraphRepoIssueRef,
	rootObs CapabilityGraphIssueObservation,
	rootCombined Issue,
	issueByRef map[CapabilityGraphRepoIssueRef]CapabilityGraphIssueObservation,
	prByRef map[CapabilityGraphRepoIssueRef]CapabilityGraphPRObservation,
	allowedRepos map[string]bool,
	allowedBranches map[string]bool,
	allowedEdges map[string]bool,
	opts CapabilityGraphEvidenceOptions,
) ([]CapabilityGraphPrerequisiteEvidence, []CapabilityGraphGap, int) {
	var results []CapabilityGraphPrerequisiteEvidence
	var walkGaps []CapabilityGraphGap
	untrustedTotal := 0

	visitedNodes := map[CapabilityGraphRepoIssueRef]bool{rootRef: true}
	evaluatedPrereqs := make(map[CapabilityGraphRepoIssueRef]CapabilityGraphPrerequisiteEvidence)
	onPath := map[CapabilityGraphRepoIssueRef]bool{rootRef: true}

	var walk func(currRef CapabilityGraphRepoIssueRef, currCombined Issue, depth int)
	walk = func(currRef CapabilityGraphRepoIssueRef, currCombined Issue, depth int) {
		meta := ResolveCapabilityMeta(currCombined)
		if meta == nil || len(meta.DependsOn) == 0 {
			return
		}
		deps := make([]CapabilityGraphRepoIssueRef, 0, len(meta.DependsOn))
		seenDep := make(map[CapabilityGraphRepoIssueRef]bool, len(meta.DependsOn))
		for _, depNum := range meta.DependsOn {
			if depNum <= 0 {
				continue
			}
			dRef := CapabilityGraphRepoIssueRef{Repository: currRef.Repository, Number: depNum}.Normalized()
			if !seenDep[dRef] {
				seenDep[dRef] = true
				deps = append(deps, dRef)
			}
		}
		sort.Slice(deps, func(i, j int) bool {
			return CompareCapabilityGraphRepoIssueRef(deps[i], deps[j]) < 0
		})

		for _, depRef := range deps {
			if onPath[depRef] {
				walkGaps = appendUniqueCapabilityGraphGap(walkGaps, CapabilityGraphGap{
					Code:           CapabilityGraphGapDependencyCycle,
					Scope:          "prerequisite",
					Repository:     depRef.Repository,
					Issue:          depRef.Number,
					Message:        fmt.Sprintf("dependency cycle detected involving prerequisite %s from %s", depRef, currRef),
					RecoveryAction: "Break the circular capability dependency before scheduling verification.",
				})
				continue
			}

			nextDepth := depth + 1
			if nextDepth > input.Policy.MaxGraphDepth {
				walkGaps = appendUniqueCapabilityGraphGap(walkGaps, CapabilityGraphGap{
					Code:           CapabilityGraphGapSourceUnavailable,
					Scope:          "prerequisite",
					Repository:     depRef.Repository,
					Issue:          depRef.Number,
					Message:        fmt.Sprintf("transitive prerequisite %s exceeds max_graph_depth (%d)", depRef, input.Policy.MaxGraphDepth),
					RecoveryAction: "Reduce prerequisite nesting depth or raise max_graph_depth within policy bounds.",
				})
				continue
			}

			if !visitedNodes[depRef] {
				if len(visitedNodes) >= input.Policy.MaxGraphNodes {
					walkGaps = appendUniqueCapabilityGraphGap(walkGaps, CapabilityGraphGap{
						Code:           CapabilityGraphGapSourceUnavailable,
						Scope:          "prerequisite",
						Repository:     depRef.Repository,
						Issue:          depRef.Number,
						Message:        fmt.Sprintf("transitive prerequisite walk at %s exceeds max_graph_nodes (%d)", depRef, input.Policy.MaxGraphNodes),
						RecoveryAction: "Reduce prerequisite graph fan-out or raise max_graph_nodes within policy bounds.",
					})
					continue
				}
				visitedNodes[depRef] = true
			}

			if _, already := evaluatedPrereqs[depRef]; already {
				continue
			}

			pEv, depCombined, canRecurse, untrusted := evaluateSinglePrerequisite(
				input, depRef, nextDepth, issueByRef, prByRef, allowedRepos, allowedBranches, allowedEdges, opts,
			)
			untrustedTotal += untrusted
			evaluatedPrereqs[depRef] = pEv

			if canRecurse {
				onPath[depRef] = true
				walk(depRef, depCombined, nextDepth)
				delete(onPath, depRef)
			}
		}
	}

	walk(rootRef, rootCombined, 0)

	results = make([]CapabilityGraphPrerequisiteEvidence, 0, len(evaluatedPrereqs))
	for _, ev := range evaluatedPrereqs {
		results = append(results, ev)
	}
	sort.Slice(results, func(i, j int) bool {
		return CompareCapabilityGraphRepoIssueRef(results[i].Prerequisite, results[j].Prerequisite) < 0
	})

	return results, walkGaps, untrustedTotal
}

func evaluateSinglePrerequisite(
	input CapabilityGraphInput,
	depRef CapabilityGraphRepoIssueRef,
	depth int,
	issueByRef map[CapabilityGraphRepoIssueRef]CapabilityGraphIssueObservation,
	prByRef map[CapabilityGraphRepoIssueRef]CapabilityGraphPRObservation,
	allowedRepos map[string]bool,
	allowedBranches map[string]bool,
	allowedEdges map[string]bool,
	opts CapabilityGraphEvidenceOptions,
) (CapabilityGraphPrerequisiteEvidence, Issue, bool, int) {
	ev := CapabilityGraphPrerequisiteEvidence{
		Prerequisite: depRef,
		Depth:        depth,
	}
	untrustedTotal := 0
	addGap := func(g CapabilityGraphGap) {
		ev.Gaps = appendUniqueCapabilityGraphGap(ev.Gaps, g)
	}

	if len(allowedRepos) > 0 && !allowedRepos[depRef.Repository] {
		addGap(CapabilityGraphGap{
			Code:           CapabilityGraphGapAuthorityUnproved,
			Scope:          "prerequisite",
			Repository:     depRef.Repository,
			Issue:          depRef.Number,
			Message:        fmt.Sprintf("prerequisite repository %q is outside policy allowed_repositories", depRef.Repository),
			RecoveryAction: "Restrict prerequisites to policy-permitted project repositories.",
		})
		return ev, Issue{}, false, untrustedTotal
	}

	depObs, ok := issueByRef[depRef]
	if !ok {
		addGap(CapabilityGraphGap{
			Code:           CapabilityGraphGapPrerequisiteAbsent,
			Scope:          "prerequisite",
			Repository:     depRef.Repository,
			Issue:          depRef.Number,
			Source:         fmt.Sprintf("github/%s/issues/%d", depRef.Repository, depRef.Number),
			Message:        fmt.Sprintf("prerequisite capability %s is missing from observations", depRef),
			RecoveryAction: "Fetch the prerequisite capability issue and its completeness report directly.",
		})
		return ev, Issue{}, false, untrustedTotal
	}

	if depObs.LookupFailed {
		addGap(CapabilityGraphGap{
			Code:           CapabilityGraphGapSourceUnavailable,
			Scope:          "prerequisite",
			Repository:     depRef.Repository,
			Issue:          depRef.Number,
			Source:         fmt.Sprintf("github/%s/issues/%d", depRef.Repository, depRef.Number),
			Message:        fmt.Sprintf("prerequisite lookup for %s failed: %s", depRef, nonEmptyOrDefault(depObs.LookupError, "lookup_failed")),
			RecoveryAction: "Retry direct lookup of the prerequisite capability issue.",
		})
		return ev, Issue{}, false, untrustedTotal
	}

	if !isCapabilityGraphTrustedActor(depObs.AuthorAssociation, input.LiveMode) {
		untrustedTotal++
		addGap(CapabilityGraphGap{
			Code:           CapabilityGraphGapAuthorityUnproved,
			Scope:          "prerequisite",
			Repository:     depRef.Repository,
			Issue:          depRef.Number,
			Message:        fmt.Sprintf("prerequisite %s author_association %q is not a trusted actor", depRef, depObs.AuthorAssociation),
			RecoveryAction: "Only accept prerequisite capabilities authored by trusted repository actors.",
		})
		return ev, Issue{}, false, untrustedTotal
	}

	comments, cGaps := collectIssueComments(depObs, "prerequisite", depRef, input.Policy)
	for _, g := range cGaps {
		addGap(g)
	}

	combined := depObs.Issue
	combined.Comments = filterTrustedComments(comments, input.LiveMode)

	reports, untrustedReps := extractTrustedCompletenessReports(depObs, comments, input.LiveMode)
	untrustedTotal += untrustedReps

	// Check reopen / revocation on the prerequisite.
	suspended, suspReason, untrustedRev := checkProofSuspension(depObs, comments, depRef, reports, opts.Revocations, input.LiveMode)
	untrustedTotal += untrustedRev
	if suspended {
		addGap(CapabilityGraphGap{
			Code:           CapabilityGraphGapRevisionUnproved,
			Scope:          "prerequisite",
			Repository:     depRef.Repository,
			Issue:          depRef.Number,
			Message:        suspReason,
			RecoveryAction: "Re-verify the reopened or revoked prerequisite capability before unblocking dependents.",
		})
	}

	if isOpen(depObs.State) {
		addGap(CapabilityGraphGap{
			Code:           CapabilityGraphGapPrerequisiteAbsent,
			Scope:          "prerequisite",
			Repository:     depRef.Repository,
			Issue:          depRef.Number,
			Message:        fmt.Sprintf("prerequisite capability %s is still open", depRef),
			RecoveryAction: "Complete and independently verify the prerequisite capability before unblocking dependents.",
		})
		return ev, combined, true, untrustedTotal
	}

	if len(reports) == 0 {
		code := CapabilityGraphGapPrerequisiteAbsent
		msg := fmt.Sprintf("prerequisite capability %s has no trusted completeness report", depRef)
		if untrustedReps > 0 {
			code = CapabilityGraphGapAuthorityUnproved
			msg = fmt.Sprintf("prerequisite capability %s has only untrusted completeness report(s) (%d rejected)", depRef, untrustedReps)
		}
		addGap(CapabilityGraphGap{
			Code:           code,
			Scope:          "prerequisite",
			Repository:     depRef.Repository,
			Issue:          depRef.Number,
			Message:        msg,
			RecoveryAction: "Attach an independent completeness report from a trusted OWNER/MEMBER/COLLABORATOR reviewer.",
		})
		return ev, combined, true, untrustedTotal
	}

	latest := reports[len(reports)-1]
	ev.Reviewer = nonEmptyOrDefault(latest.extras.Reviewer, latest.author)

	// Verify assigned reviewer / reviewer group if specified.
	if assigned, ok := opts.AssignedReviewerByIssue[depRef]; ok && strings.TrimSpace(assigned) != "" {
		actualReviewer := nonEmptyOrDefault(latest.extras.Reviewer, latest.author)
		if !strings.EqualFold(strings.TrimSpace(actualReviewer), strings.TrimSpace(assigned)) {
			addGap(CapabilityGraphGap{
				Code:           CapabilityGraphGapAuthorityUnproved,
				Scope:          "prerequisite",
				Repository:     depRef.Repository,
				Issue:          depRef.Number,
				Message:        fmt.Sprintf("prerequisite %s completeness report reviewer %q does not match assigned reviewer %q", depRef, actualReviewer, assigned),
				RecoveryAction: "Obtain a completeness report from the assigned independent verifier.",
			})
		}
	}
	if assignedGroup, ok := opts.AssignedGroupByIssue[depRef]; ok && strings.TrimSpace(assignedGroup) != "" {
		actualGroup := NormalizeIndependenceGroup(nonEmptyOrDefault(latest.extras.ReviewerGroup, nonEmptyOrDefault(latest.extras.Reviewer, latest.author)))
		wantGroup := NormalizeIndependenceGroup(assignedGroup)
		if actualGroup == "" || actualGroup != wantGroup {
			addGap(CapabilityGraphGap{
				Code:           CapabilityGraphGapAuthorityUnproved,
				Scope:          "prerequisite",
				Repository:     depRef.Repository,
				Issue:          depRef.Number,
				Message:        fmt.Sprintf("prerequisite %s completeness report reviewer group %q does not match assigned group %q", depRef, actualGroup, wantGroup),
				RecoveryAction: "Obtain a completeness report from the assigned independent reviewer group.",
			})
		}
	}

	// Verify target, verdict, and full 40-char verified revision SHA.
	if latest.report.CapabilityIssue != depRef.Number {
		addGap(CapabilityGraphGap{
			Code:           CapabilityGraphGapRevisionUnproved,
			Scope:          "prerequisite",
			Repository:     depRef.Repository,
			Issue:          depRef.Number,
			Message:        fmt.Sprintf("prerequisite completeness report targets #%d, expected #%d", latest.report.CapabilityIssue, depRef.Number),
			RecoveryAction: "Attach a completeness report explicitly targeting this prerequisite issue.",
		})
	}
	if !strings.EqualFold(strings.TrimSpace(latest.report.Verdict), "complete") {
		addGap(CapabilityGraphGap{
			Code:           CapabilityGraphGapRevisionUnproved,
			Scope:          "prerequisite",
			Repository:     depRef.Repository,
			Issue:          depRef.Number,
			Message:        fmt.Sprintf("prerequisite %s completeness report verdict is %q (must be complete)", depRef, latest.report.Verdict),
			RecoveryAction: "Resolve prerequisite blocking gaps and complete independent verification.",
		})
	}
	verSHA := strings.ToLower(strings.TrimSpace(latest.report.VerificationSHA))
	if !authorityFullSHARe.MatchString(verSHA) {
		addGap(CapabilityGraphGap{
			Code:           CapabilityGraphGapRevisionUnproved,
			Scope:          "prerequisite",
			Repository:     depRef.Repository,
			Issue:          depRef.Number,
			Message:        fmt.Sprintf("prerequisite %s completeness report verification_sha %q is not a full 40-hex commit SHA", depRef, latest.report.VerificationSHA),
			RecoveryAction: "Re-verify prerequisite against a full 40-character verified revision SHA.",
		})
	}

	// Verify approved spec digest if recorded on prerequisite, arch review, or report.
	rawSpec := strings.ToLower(strings.TrimSpace(depObs.SpecDigestSHA256))
	if rawSpec != "" {
		if repSpec := strings.ToLower(strings.TrimSpace(latest.extras.SpecDigestSHA256)); repSpec != "" && repSpec != rawSpec {
			addGap(CapabilityGraphGap{
				Code:           CapabilityGraphGapRevisionUnproved,
				Scope:          "prerequisite",
				Repository:     depRef.Repository,
				Issue:          depRef.Number,
				Message:        fmt.Sprintf("prerequisite %s completeness report spec_digest_sha256 %s disagrees with approved %s", depRef, shortSHA(repSpec), shortSHA(rawSpec)),
				RecoveryAction: "Re-verify prerequisite against the approved specification digest.",
			})
		}
	}
	archReviews, ignoredArchReviews := ResolveArchReviews(combined)
	untrustedTotal += ignoredArchReviews
	for i := len(archReviews) - 1; i >= 0; i-- {
		if strings.EqualFold(strings.TrimSpace(archReviews[i].Verdict), "APPROVE") {
			approvedSpec := strings.ToLower(strings.TrimSpace(archReviews[i].SpecDigestSHA256))
			if approvedSpec != "" {
				currentSpec := rawSpec
				if currentSpec == "" {
					currentSpec = ComputeSpecDigest(combined)
				}
				if currentSpec != approvedSpec {
					addGap(CapabilityGraphGap{
						Code:           CapabilityGraphGapRevisionUnproved,
						Scope:          "prerequisite",
						Repository:     depRef.Repository,
						Issue:          depRef.Number,
						Message:        fmt.Sprintf("prerequisite %s spec digest %s disagrees with approved architecture review spec digest %s", depRef, shortSHA(currentSpec), shortSHA(approvedSpec)),
						RecoveryAction: "Re-approve and re-verify the prerequisite after specification edits.",
					})
				}
			}
			break
		}
	}

	// Reuse ValidateCompletenessReportWithOptions for criteria, ADR digest, and
	// architectural invariant verification.
	compOpts := CompletenessValidationOptions{
		ADRRootDir:        opts.ADRRootDir,
		ADRDir:            opts.ADRDir,
		ADRDocuments:      opts.ADRDocuments,
		ExpectedADRIDs:    depObs.ApprovedADRIDs,
		ExpectedADRDigest: depObs.ADRDigestSHA256,
	}
	val := ValidateCompletenessReportWithOptions(combined, latest.report, verSHA, compOpts)
	if !val.Valid {
		addGap(CapabilityGraphGap{
			Code:           CapabilityGraphGapRevisionUnproved,
			Scope:          "prerequisite",
			Repository:     depRef.Repository,
			Issue:          depRef.Number,
			Message:        fmt.Sprintf("prerequisite %s failed completeness validation: %s", depRef, strings.Join(val.Errors, "; ")),
			RecoveryAction: "Re-verify prerequisite completeness against current approved ADR and acceptance criteria.",
		})
	}

	// Verify closure binding (modern closure_digest or legacy report proof).
	closureBinding, legacyAccepted, closureGap := verifyPrerequisiteClosureBinding(
		input, depRef, depObs, latest, verSHA, issueByRef, prByRef, allowedRepos, allowedBranches, allowedEdges, opts,
	)
	if closureGap != nil {
		addGap(*closureGap)
	}

	if len(ev.Gaps) == 0 {
		ev.Verified = true
		ev.CompletenessSHA = verSHA
		ev.ClosureBinding = closureBinding
		ev.LegacyAccepted = legacyAccepted
	}

	return ev, combined, true, untrustedTotal
}

func verifyPrerequisiteClosureBinding(
	input CapabilityGraphInput,
	depRef CapabilityGraphRepoIssueRef,
	depObs CapabilityGraphIssueObservation,
	latest observedCompletenessReport,
	verSHA string,
	issueByRef map[CapabilityGraphRepoIssueRef]CapabilityGraphIssueObservation,
	prByRef map[CapabilityGraphRepoIssueRef]CapabilityGraphPRObservation,
	allowedRepos map[string]bool,
	allowedBranches map[string]bool,
	allowedEdges map[string]bool,
	opts CapabilityGraphEvidenceOptions,
) (closureBinding string, legacyAccepted bool, gap *CapabilityGraphGap) {
	// Collect all declared child refs for this prerequisite (from SubIssues and
	// materialized SliceMeta entries) in deterministic order.
	childRefSet := make(map[CapabilityGraphRepoIssueRef]bool)
	for _, subNum := range depObs.SubIssues {
		if subNum > 0 {
			childRefSet[CapabilityGraphRepoIssueRef{Repository: depRef.Repository, Number: subNum}] = true
		}
	}
	for ref, obs := range issueByRef {
		if ref == depRef || ref.Repository != depRef.Repository {
			continue
		}
		if sm := ResolveSliceMeta(obs.Issue); sm != nil && sm.ParentCapability == depRef.Number {
			childRefSet[ref] = true
		}
	}
	childRefs := make([]CapabilityGraphRepoIssueRef, 0, len(childRefSet))
	for ref := range childRefSet {
		childRefs = append(childRefs, ref)
	}
	sort.Slice(childRefs, func(i, j int) bool {
		return CompareCapabilityGraphRepoIssueRef(childRefs[i], childRefs[j]) < 0
	})
	hasDeclaredChildren := len(childRefs) > 0 || depObs.Decomposition != nil

	if proof, hasProof := opts.LegacyClosureProofs[depRef]; hasProof {
		recRev := strings.ToLower(strings.TrimSpace(proof.RecordedRevision))
		if !proof.CoversClosure || (recRev != "" && recRev != verSHA) {
			return "", false, &CapabilityGraphGap{
				Code:           CapabilityGraphGapRevisionUnproved,
				Scope:          "prerequisite",
				Repository:     depRef.Repository,
				Issue:          depRef.Number,
				Message:        fmt.Sprintf("legacy completeness report on %s does not prove the same closure (covers=%v recorded_revision=%q report_sha=%q)", depRef, proof.CoversClosure, proof.RecordedRevision, verSHA),
				RecoveryAction: "Re-verify prerequisite capability against its current merged closure.",
			}
		}
		if cd := strings.ToLower(strings.TrimSpace(proof.ClosureDigest)); sha256Hex64Re.MatchString(cd) {
			return cd, true, nil
		}
		return "legacy-verified-sha:" + verSHA, true, nil
	}

	reportClosure := strings.ToLower(strings.TrimSpace(latest.extras.ClosureDigest))
	if reportClosure != "" && !sha256Hex64Re.MatchString(reportClosure) {
		return "", false, &CapabilityGraphGap{
			Code:           CapabilityGraphGapRevisionUnproved,
			Scope:          "prerequisite",
			Repository:     depRef.Repository,
			Issue:          depRef.Number,
			Message:        fmt.Sprintf("prerequisite %s completeness report has malformed closure_digest %q", depRef, latest.extras.ClosureDigest),
			RecoveryAction: "Attach a valid 64-character lowercase SHA-256 closure_digest.",
		}
	}

	if hasDeclaredChildren {
		// Verify that every declared child of the prerequisite is proved merged and
		// none merged after the report's VerifiedAt (legacy closure drift check).
		for _, cRef := range childRefs {
			cObs, ok := issueByRef[cRef]
			if !ok {
				return "", false, &CapabilityGraphGap{
					Code:           CapabilityGraphGapRevisionUnproved,
					Scope:          "prerequisite",
					Repository:     depRef.Repository,
					Issue:          depRef.Number,
					Message:        fmt.Sprintf("prerequisite %s legacy report cannot prove closure: child %s missing", depRef, cRef),
					RecoveryAction: "Fetch prerequisite child slice evidence or re-verify prerequisite.",
				}
			}
			ignored := 0
			cEv := evaluateChildSliceEvidence(
				input, cObs, cRef, fmt.Sprintf("%s#%d", cRef.Repository, cRef.Number),
				CapabilityGraphSliceRoleRequired, isCapabilityGraphTrustedActor(cObs.AuthorAssociation, input.LiveMode),
				nil, CapabilityGraphSliceRequirement{RequiredPRCount: 1}, allowedRepos, allowedBranches, allowedEdges, prByRef, &ignored,
			)
			if !cEv.Merged {
				return "", false, &CapabilityGraphGap{
					Code:           CapabilityGraphGapRevisionUnproved,
					Scope:          "prerequisite",
					Repository:     depRef.Repository,
					Issue:          depRef.Number,
					Message:        fmt.Sprintf("prerequisite %s completeness report does not cover unmerged child %s", depRef, cRef),
					RecoveryAction: "Merge all prerequisite slices and re-verify prerequisite completeness.",
				}
			}
			if !latest.report.VerifiedAt.IsZero() {
				for _, pr := range cEv.ProvedPRs {
					pObs := prByRef[CapabilityGraphRepoIssueRef{Repository: pr.Repository, Number: pr.Number}]
					if pObs.MergedAt != nil && pObs.MergedAt.After(latest.report.VerifiedAt) {
						return "", false, &CapabilityGraphGap{
							Code:           CapabilityGraphGapRevisionUnproved,
							Scope:          "prerequisite",
							Repository:     depRef.Repository,
							Issue:          depRef.Number,
							Message:        fmt.Sprintf("prerequisite %s child PR #%d merged after completeness report verified_at", depRef, pr.Number),
							RecoveryAction: "Re-verify prerequisite completeness after subsequent child merge.",
						}
					}
				}
			}
		}
	}

	if reportClosure != "" {
		return reportClosure, false, nil
	}
	// Legacy report accepted only because full verified revision SHA, complete
	// criteria/ADR validation, and observed child evidence prove the same closure.
	return "legacy-verified-sha:" + verSHA, true, nil
}

// ComputeClosureDigest computes the canonical RFC 8785 UTF-8 JSON payload and
// lowercase SHA-256 closure_digest for evidence. An actionable digest is
// emitted ONLY when evidence.ClosureProved is true and the closure is not
// suspended (ADR-0005 INV-0005-02).
func ComputeClosureDigest(evidence CapabilityGraphParentEvidence) ClosureDigestResult {
	if evidence.Suspended {
		return ClosureDigestResult{
			Actionable: false,
			Suspended:  true,
			Reason:     nonEmptyOrDefault(evidence.SuspensionReason, "closure proof suspended by reopen or revocation event"),
			Gaps:       append([]CapabilityGraphGap(nil), evidence.Gaps...),
		}
	}
	if !evidence.ClosureProved {
		reason := "closure is not fully proved"
		if len(evidence.Gaps) > 0 {
			reason = fmt.Sprintf("closure unproved: %s (%s)", evidence.Gaps[0].Code, evidence.Gaps[0].Message)
		} else if evidence.DeclaredRequiredCount+evidence.DeclaredCorrectiveCount == 0 {
			reason = "closure unproved: zero declared slices"
		} else if evidence.ProvedMergedCount < evidence.DeclaredRequiredCount || evidence.ProvedCorrectiveMergedCount < evidence.DeclaredCorrectiveCount {
			reason = fmt.Sprintf("closure unproved: %d/%d required and %d/%d corrective slices merged",
				evidence.ProvedMergedCount, evidence.DeclaredRequiredCount,
				evidence.ProvedCorrectiveMergedCount, evidence.DeclaredCorrectiveCount)
		}
		return ClosureDigestResult{
			Actionable: false,
			Reason:     reason,
			Gaps:       append([]CapabilityGraphGap(nil), evidence.Gaps...),
		}
	}

	payload := CapabilityGraphClosurePayload{
		Domain:           CapabilityGraphClosureDigestDomain,
		Project:          strings.TrimSpace(evidence.Project),
		Parent:           evidence.Parent.Normalized(),
		SpecDigestSHA256: strings.ToLower(strings.TrimSpace(evidence.SpecDigestSHA256)),
		ADRDigestSHA256:  strings.ToLower(strings.TrimSpace(evidence.ADRDigestSHA256)),
		Slices:           make([]CapabilityGraphClosureSlice, 0, len(evidence.Slices)),
		Prerequisites:    make([]CapabilityGraphClosurePrerequisite, 0, len(evidence.Prerequisites)),
	}

	for _, sl := range evidence.Slices {
		if !sl.Merged || len(sl.ProvedPRs) == 0 {
			return ClosureDigestResult{
				Actionable: false,
				Reason:     fmt.Sprintf("closure unproved: slice %q has no proved merged PRs", sl.SliceKey),
				Gaps:       append([]CapabilityGraphGap(nil), evidence.Gaps...),
			}
		}
		prs := make([]CapabilityGraphClosureSlicePR, 0, len(sl.ProvedPRs))
		for _, p := range sl.ProvedPRs {
			prs = append(prs, CapabilityGraphClosureSlicePR{
				Repository: strings.ToLower(strings.TrimSpace(p.Repository)),
				Number:     p.Number,
				MergeSHA:   strings.ToLower(strings.TrimSpace(p.MergeSHA)),
			})
		}
		payload.Slices = append(payload.Slices, CapabilityGraphClosureSlice{
			SliceKey:   strings.TrimSpace(sl.SliceKey),
			Repository: strings.ToLower(strings.TrimSpace(sl.Issue.Repository)),
			Issue:      sl.Issue.Number,
			Role:       strings.ToLower(strings.TrimSpace(sl.Role)),
			PRs:        prs,
		})
	}

	for _, prq := range evidence.Prerequisites {
		if !prq.Verified {
			return ClosureDigestResult{
				Actionable: false,
				Reason:     fmt.Sprintf("closure unproved: prerequisite %s is not verified", prq.Prerequisite),
				Gaps:       append([]CapabilityGraphGap(nil), evidence.Gaps...),
			}
		}
		norm := prq.Prerequisite.Normalized()
		payload.Prerequisites = append(payload.Prerequisites, CapabilityGraphClosurePrerequisite{
			Repository:      norm.Repository,
			Number:          norm.Number,
			CompletenessSHA: strings.ToLower(strings.TrimSpace(prq.CompletenessSHA)),
			ClosureBinding:  strings.ToLower(strings.TrimSpace(prq.ClosureBinding)),
		})
	}

	digest, canonicalBytes, err := ComputeClosureDigestFromPayload(payload)
	if err != nil {
		return ClosureDigestResult{
			Actionable: false,
			Reason:     err.Error(),
			Gaps:       append([]CapabilityGraphGap(nil), evidence.Gaps...),
		}
	}

	normPayload := normalizeClosurePayload(payload)
	return ClosureDigestResult{
		Actionable:    true,
		Digest:        digest,
		CanonicalJSON: string(canonicalBytes),
		Payload:       &normPayload,
	}
}

// ComputeClosureDigestFromPayload validates, canonicalizes, serializes with
// RFC 8785 (JCS), and hashes a CapabilityGraphClosurePayload using lowercase
// SHA-256. Zero external dependencies are used.
func ComputeClosureDigestFromPayload(payload CapabilityGraphClosurePayload) (string, []byte, error) {
	norm := normalizeClosurePayload(payload)
	if err := validateClosurePayload(norm); err != nil {
		return "", nil, err
	}
	canonicalBytes, err := MarshalCanonicalJSONRFC8785(norm)
	if err != nil {
		return "", nil, fmt.Errorf("%w: %v", ErrInvalidClosureDigestPayload, err)
	}
	sum := sha256.Sum256(canonicalBytes)
	return hex.EncodeToString(sum[:]), canonicalBytes, nil
}

func normalizeClosurePayload(p CapabilityGraphClosurePayload) CapabilityGraphClosurePayload {
	out := CapabilityGraphClosurePayload{
		Domain:           strings.TrimSpace(p.Domain),
		Project:          strings.TrimSpace(p.Project),
		Parent:           p.Parent.Normalized(),
		SpecDigestSHA256: strings.ToLower(strings.TrimSpace(p.SpecDigestSHA256)),
		ADRDigestSHA256:  strings.ToLower(strings.TrimSpace(p.ADRDigestSHA256)),
		Slices:           make([]CapabilityGraphClosureSlice, 0, len(p.Slices)),
		Prerequisites:    make([]CapabilityGraphClosurePrerequisite, 0, len(p.Prerequisites)),
	}
	if out.Domain == "" {
		out.Domain = CapabilityGraphClosureDigestDomain
	}

	for _, sl := range p.Slices {
		prs := make([]CapabilityGraphClosureSlicePR, 0, len(sl.PRs))
		for _, pr := range sl.PRs {
			prs = append(prs, CapabilityGraphClosureSlicePR{
				Repository: strings.ToLower(strings.TrimSpace(pr.Repository)),
				Number:     pr.Number,
				MergeSHA:   strings.ToLower(strings.TrimSpace(pr.MergeSHA)),
			})
		}
		sort.Slice(prs, func(i, j int) bool {
			if prs[i].Repository != prs[j].Repository {
				return prs[i].Repository < prs[j].Repository
			}
			if prs[i].Number != prs[j].Number {
				return prs[i].Number < prs[j].Number
			}
			return prs[i].MergeSHA < prs[j].MergeSHA
		})
		role := strings.ToLower(strings.TrimSpace(sl.Role))
		if role == "" {
			role = CapabilityGraphSliceRoleRequired
		}
		out.Slices = append(out.Slices, CapabilityGraphClosureSlice{
			SliceKey:   strings.TrimSpace(sl.SliceKey),
			Repository: strings.ToLower(strings.TrimSpace(sl.Repository)),
			Issue:      sl.Issue,
			Role:       role,
			PRs:        prs,
		})
	}
	sort.Slice(out.Slices, func(i, j int) bool {
		if out.Slices[i].SliceKey != out.Slices[j].SliceKey {
			return out.Slices[i].SliceKey < out.Slices[j].SliceKey
		}
		if out.Slices[i].Repository != out.Slices[j].Repository {
			return out.Slices[i].Repository < out.Slices[j].Repository
		}
		if out.Slices[i].Issue != out.Slices[j].Issue {
			return out.Slices[i].Issue < out.Slices[j].Issue
		}
		return out.Slices[i].Role < out.Slices[j].Role
	})

	for _, prq := range p.Prerequisites {
		out.Prerequisites = append(out.Prerequisites, CapabilityGraphClosurePrerequisite{
			Repository:      strings.ToLower(strings.TrimSpace(prq.Repository)),
			Number:          prq.Number,
			CompletenessSHA: strings.ToLower(strings.TrimSpace(prq.CompletenessSHA)),
			ClosureBinding:  strings.ToLower(strings.TrimSpace(prq.ClosureBinding)),
		})
	}
	sort.Slice(out.Prerequisites, func(i, j int) bool {
		if out.Prerequisites[i].Repository != out.Prerequisites[j].Repository {
			return out.Prerequisites[i].Repository < out.Prerequisites[j].Repository
		}
		if out.Prerequisites[i].Number != out.Prerequisites[j].Number {
			return out.Prerequisites[i].Number < out.Prerequisites[j].Number
		}
		if out.Prerequisites[i].CompletenessSHA != out.Prerequisites[j].CompletenessSHA {
			return out.Prerequisites[i].CompletenessSHA < out.Prerequisites[j].CompletenessSHA
		}
		return out.Prerequisites[i].ClosureBinding < out.Prerequisites[j].ClosureBinding
	})

	return out
}

func validateClosurePayload(p CapabilityGraphClosurePayload) error {
	if p.Domain != CapabilityGraphClosureDigestDomain {
		return fmt.Errorf("%w: unexpected domain %q", ErrInvalidClosureDigestPayload, p.Domain)
	}
	if p.Project == "" {
		return fmt.Errorf("%w: project must be non-empty", ErrInvalidClosureDigestPayload)
	}
	if !p.Parent.Valid() {
		return fmt.Errorf("%w: invalid parent ref %s", ErrInvalidClosureDigestPayload, p.Parent)
	}
	if !sha256Hex64Re.MatchString(p.SpecDigestSHA256) {
		return fmt.Errorf("%w: invalid spec_digest_sha256 %q", ErrInvalidClosureDigestPayload, p.SpecDigestSHA256)
	}
	if !sha256Hex64Re.MatchString(p.ADRDigestSHA256) {
		return fmt.Errorf("%w: invalid adr_digest_sha256 %q", ErrInvalidClosureDigestPayload, p.ADRDigestSHA256)
	}
	if len(p.Slices) == 0 {
		return fmt.Errorf("%w: closure must include at least one proved slice", ErrInvalidClosureDigestPayload)
	}
	for _, sl := range p.Slices {
		if sl.SliceKey == "" {
			return fmt.Errorf("%w: slice missing slice_key", ErrInvalidClosureDigestPayload)
		}
		if !isValidRepoSlug(sl.Repository) || sl.Issue <= 0 {
			return fmt.Errorf("%w: slice %q has invalid issue ref %s#%d", ErrInvalidClosureDigestPayload, sl.SliceKey, sl.Repository, sl.Issue)
		}
		if sl.Role != CapabilityGraphSliceRoleRequired && sl.Role != CapabilityGraphSliceRoleCorrective {
			return fmt.Errorf("%w: slice %q has invalid role %q", ErrInvalidClosureDigestPayload, sl.SliceKey, sl.Role)
		}
		if len(sl.PRs) == 0 {
			return fmt.Errorf("%w: slice %q has zero proved PRs", ErrInvalidClosureDigestPayload, sl.SliceKey)
		}
		for _, pr := range sl.PRs {
			if !isValidRepoSlug(pr.Repository) || pr.Number <= 0 {
				return fmt.Errorf("%w: slice %q has invalid PR ref %s#%d", ErrInvalidClosureDigestPayload, sl.SliceKey, pr.Repository, pr.Number)
			}
			if !authorityFullSHARe.MatchString(pr.MergeSHA) {
				return fmt.Errorf("%w: slice %q PR %s#%d merge_sha %q is not a full 40-hex SHA", ErrInvalidClosureDigestPayload, sl.SliceKey, pr.Repository, pr.Number, pr.MergeSHA)
			}
		}
	}
	for _, prq := range p.Prerequisites {
		if !isValidRepoSlug(prq.Repository) || prq.Number <= 0 {
			return fmt.Errorf("%w: invalid prerequisite ref %s#%d", ErrInvalidClosureDigestPayload, prq.Repository, prq.Number)
		}
		if !authorityFullSHARe.MatchString(prq.CompletenessSHA) {
			return fmt.Errorf("%w: prerequisite %s#%d completeness_sha %q is not a full 40-hex SHA", ErrInvalidClosureDigestPayload, prq.Repository, prq.Number, prq.CompletenessSHA)
		}
		if prq.ClosureBinding == "" {
			return fmt.Errorf("%w: prerequisite %s#%d missing closure_binding", ErrInvalidClosureDigestPayload, prq.Repository, prq.Number)
		}
	}
	return nil
}

// MarshalCanonicalJSONRFC8785 serializes any JSON-compatible Go value into
// canonical RFC 8785 (JCS) UTF-8 JSON bytes using only the Go standard library
// (encoding/json without HTML escaping, no insignificant whitespace, UTF-16
// code-unit object key sorting, and RFC 8785 string/number formatting).
func MarshalCanonicalJSONRFC8785(v any) ([]byte, error) {
	var rawBuf bytes.Buffer
	enc := json.NewEncoder(&rawBuf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(rawBuf.Bytes()))
	dec.UseNumber()
	var parsed any
	if err := dec.Decode(&parsed); err != nil {
		return nil, err
	}
	var out bytes.Buffer
	if err := writeRFC8785Value(&out, parsed); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func writeRFC8785Value(buf *bytes.Buffer, v any) error {
	switch val := v.(type) {
	case nil:
		buf.WriteString("null")
		return nil
	case bool:
		if val {
			buf.WriteString("true")
		} else {
			buf.WriteString("false")
		}
		return nil
	case string:
		writeRFC8785String(buf, val)
		return nil
	case json.Number:
		return writeRFC8785Number(buf, val.String())
	case float64:
		return writeRFC8785Float64(buf, val)
	case []any:
		buf.WriteByte('[')
		for i, elem := range val {
			if i > 0 {
				buf.WriteByte(',')
			}
			if err := writeRFC8785Value(buf, elem); err != nil {
				return err
			}
		}
		buf.WriteByte(']')
		return nil
	case map[string]any:
		keys := make([]string, 0, len(val))
		for k := range val {
			keys = append(keys, k)
		}
		sort.Slice(keys, func(i, j int) bool {
			return compareUTF16CodeUnits(keys[i], keys[j]) < 0
		})
		buf.WriteByte('{')
		for i, k := range keys {
			if i > 0 {
				buf.WriteByte(',')
			}
			writeRFC8785String(buf, k)
			buf.WriteByte(':')
			if err := writeRFC8785Value(buf, val[k]); err != nil {
				return err
			}
		}
		buf.WriteByte('}')
		return nil
	default:
		return fmt.Errorf("unsupported RFC 8785 value type %T", v)
	}
}

// writeRFC8785String writes s as a canonical RFC 8785 JSON string: no HTML
// escaping, literal UTF-8 for all scalar values >= 0x20 except '"' and '\',
// shorthand escapes for \b/\t/\n/\f/\r, and lowercase \u00xx for other controls.
func writeRFC8785String(buf *bytes.Buffer, s string) {
	buf.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			buf.WriteString(`\"`)
		case '\\':
			buf.WriteString(`\\`)
		case '\b':
			buf.WriteString(`\b`)
		case '\t':
			buf.WriteString(`\t`)
		case '\n':
			buf.WriteString(`\n`)
		case '\f':
			buf.WriteString(`\f`)
		case '\r':
			buf.WriteString(`\r`)
		default:
			if r >= 0 && r < 0x20 {
				fmt.Fprintf(buf, `\u%04x`, r)
			} else {
				buf.WriteRune(r)
			}
		}
	}
	buf.WriteByte('"')
}

func writeRFC8785Number(buf *bytes.Buffer, raw string) error {
	// Exact integer path (covers all IDs, issue numbers, PR numbers).
	if i, err := strconv.ParseInt(raw, 10, 64); err == nil {
		buf.WriteString(strconv.FormatInt(i, 10))
		return nil
	}
	if u, err := strconv.ParseUint(raw, 10, 64); err == nil {
		buf.WriteString(strconv.FormatUint(u, 10))
		return nil
	}
	f, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return err
	}
	return writeRFC8785Float64(buf, f)
}

func writeRFC8785Float64(buf *bytes.Buffer, f float64) error {
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return fmt.Errorf("non-finite float %v cannot be serialized as RFC 8785 JSON", f)
	}
	if f == 0 {
		buf.WriteByte('0')
		return nil
	}
	// RFC 8785 Section 3.2.2.3 (ES6 Number.prototype.toString): use decimal
	// notation for 1e-6 <= |f| < 1e21 and exponential otherwise.
	abs := math.Abs(f)
	if abs >= 1e-6 && abs < 1e21 {
		buf.WriteString(strconv.FormatFloat(f, 'f', -1, 64))
		return nil
	}
	s := strconv.FormatFloat(f, 'e', -1, 64)
	// Strip leading zero from 2-digit exponent if single-digit (e.g. e+07 -> e+7, e-07 -> e-7).
	if idx := strings.IndexByte(s, 'e'); idx > 0 && idx+2 < len(s) {
		sign := s[idx+1]
		exp := strings.TrimLeft(s[idx+2:], "0")
		if exp == "" {
			exp = "0"
		}
		s = s[:idx+1] + string(sign) + exp
	}
	buf.WriteString(s)
	return nil
}

// compareUTF16CodeUnits compares two UTF-8 strings by their UTF-16 code unit
// sequences as specified in RFC 8785 Section 3.2.3.
func compareUTF16CodeUnits(a, b string) int {
	if a == b {
		return 0
	}
	ua := utf16.Encode([]rune(a))
	ub := utf16.Encode([]rune(b))
	n := len(ua)
	if len(ub) < n {
		n = len(ub)
	}
	for i := 0; i < n; i++ {
		if ua[i] < ub[i] {
			return -1
		}
		if ua[i] > ub[i] {
			return 1
		}
	}
	if len(ua) < len(ub) {
		return -1
	}
	if len(ua) > len(ub) {
		return 1
	}
	return 0
}

func appendUniqueCapabilityGraphGap(gaps []CapabilityGraphGap, g CapabilityGraphGap) []CapabilityGraphGap {
	for _, existing := range gaps {
		if existing.Code == g.Code &&
			existing.Scope == g.Scope &&
			existing.Repository == g.Repository &&
			existing.Issue == g.Issue &&
			existing.SliceKey == g.SliceKey &&
			existing.Source == g.Source &&
			existing.Message == g.Message {
			return gaps
		}
	}
	return append(gaps, g)
}

func nonEmptyOrDefault(s, fallback string) string {
	if trimmed := strings.TrimSpace(s); trimmed != "" {
		return trimmed
	}
	return fallback
}
