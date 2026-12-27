package factorycontrol

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

const (
	// EmptyADRDigestSHA256 is the canonical SHA-256 digest when an architecture
	// review cites zero ADRs: sha256("planfi-adr-digest/v1\nnone\n").
	EmptyADRDigestSHA256 = "f62fafa5600de59478f49dbc6850bf58cbcc973c753ca137f06242d3862eeaed"
)

var (
	controlMarkerStripRe                   = regexp.MustCompile(`(?is)<!--\s*planfi-(?:arch-review|arch-exemption|decomposition|completeness-report|factory-status)\s*:.*?-->`)
	nonSpecCommentRe                       = regexp.MustCompile(`(?is)<!--\s*planfi-(?:arch-review|arch-exemption|decomposition|completeness-report|factory-status)\s*:`)
	standaloneEscalationProvenancePrefixRe = regexp.MustCompile(`(?s)^planfi-escalation-provenance\s*:\s*(\{.*\})$`)
	standaloneAdjudicationPrefixRe         = regexp.MustCompile(`(?s)^planfi-adjudication\s*:\s*(\{.*\})$`)
	standaloneArchRemediationPrefixRe      = regexp.MustCompile(`(?s)^planfi-arch-remediation\s*:\s*(\{.*\})$`)
	strictCohesionIDRe                     = regexp.MustCompile(`^COH-[1-9][0-9]*$`)
	archReviewMarkerRe                     = regexp.MustCompile(`(?is)<!--\s*planfi-arch-review\s*:(.*?)-->`)
	archExemptionRe                        = regexp.MustCompile(`(?is)<!--\s*planfi-arch-exemption\s*:(.*?)-->`)
	specMetaMarkerRe                       = regexp.MustCompile(`(?is)<!--\s*planfi-(?:scope-assessment|capability-meta)\s*:`)
	adrDraftBlockRe                        = regexp.MustCompile(`(?is)<!--\s*planfi-adr-draft\s*:\s*([A-Za-z0-9_-]+)\s*-->(.*?)<!--\s*/planfi-adr-draft\s*-->`)
	adrIDFormatRe                          = regexp.MustCompile(`^ADR-([0-9]{4,})$`)

	markdownHeadingRe  = regexp.MustCompile(`^(#{1,6})\s+(.+?)\s*$`)
	excludedHeadingRe  = regexp.MustCompile(`(?i)\b(?:out\s+of\s+scope|exclusions?|non[-\s]?goals?|not\s+in\s+scope|unchanged)\b`)
	inlineOutOfScopeRe = regexp.MustCompile(`(?i)^\s*(?:[-*+]\s*)?(?:out\s+of\s+scope|exclusions?|non[-\s]?goals?)\s*:`)

	clauseSplitRe      = regexp.MustCompile(`(?:\.(?:\s+|$)|[;!?]+|\s*,\s*|\s+(?:but|however|whereas)\s+)`)
	leadingNegationRe  = regexp.MustCompile(`(?i)\b(?:no|zero|without|not|never|none|avoid(?:s|ing)?|does\s+not|do\s+not|doesn't|don't|won't|will\s+not|cannot|can't|unchanged|untouched|exempt(?:\s+from)?)\b`)
	trailingNegationRe = regexp.MustCompile(`(?i)^\s*(?::\s*(?:none|no|0|n/a|false|unchanged)|(?:is|are)\s+(?:not\s+(?:required|needed|changed|touched|affected)|unchanged|untouched|out\s+of\s+scope))`)

	storageTextPatterns = []*regexp.Regexp{
		regexp.MustCompile(`(?i)internal/storage/\d{3}\.sql`),
		regexp.MustCompile(`(?i)\b(?:schema|storage|sqlite|postgres(?:ql)?)\s+migrations?\b`),
		regexp.MustCompile(`(?i)\bnew\s+household\.store\s+collections?\b`),
		regexp.MustCompile(`(?i)\bhousehold\.store\s+collections?\b`),
		regexp.MustCompile(`(?i)\bnew\s+(?:sqlite|postgres(?:ql)?|storage)\s+(?:table|schema|collection)s?\b`),
	}

	securityTextPatterns = []*regexp.Regexp{
		regexp.MustCompile(`(?i)\bviewscope\b`),
		regexp.MustCompile(`(?i)\bplfienc\b`),
		regexp.MustCompile(`(?i)\bbackup\s+encryption\b`),
		regexp.MustCompile(`(?i)\btrust\s+boundar(?:y|ies)\b`),
		regexp.MustCompile(`(?i)\bauthentication\b`),
		regexp.MustCompile(`(?i)\bauthorization\b`),
		regexp.MustCompile(`(?i)\bmcp\s+write\b`),
		regexp.MustCompile(`(?i)\bstaging\s+fence\b`),
		regexp.MustCompile(`(?i)\bpr-reviewer-gate\b`),
		regexp.MustCompile(`(?i)\bfactory-control\b.*\b(?:enforcement|gate)\b`),
		regexp.MustCompile(`(?i)\b(?:enforcement|approval)\s+gate\b`),
	}

	contractTextPatterns = []*regexp.Regexp{
		regexp.MustCompile(`(?i)\bbreaking\s+(?:apiversion|public\s+contract|contract|go\s+planning|planning\s+signature|wire\s+format)s?\b`),
		regexp.MustCompile(`(?i)\bapiversion\s*(?:2|bump|change|break(?:ing)?)\b`),
		regexp.MustCompile(`(?i)\bnew\s+(?:top-level\s+)?ops\s+domain\b`),
		regexp.MustCompile(`(?i)\bnew\s+(?:money|observation\[t\]|wire)\s+types?\b`),
		regexp.MustCompile(`(?i)\bnew\s+quotes\.provider\b`),
		regexp.MustCompile(`(?i)\bexternal\s+(?:data\s+)?feed\s+interface\b`),
	}

	taxRolloverPatterns = []*regexp.Regexp{
		regexp.MustCompile(`(?i)\bplanfi-tax-year-rollover\b`),
		regexp.MustCompile(`(?i)\btax[-\s]year\s+rollover\b`),
		regexp.MustCompile(`(?i)\bannual\s+(?:statutory|tax[-\s]year)\b`),
		regexp.MustCompile(`(?i)\btax-rules-20\d{2}\.json\b`),
	}
)

// ArchReviewVerdict matches the locked #1032 `<!-- planfi-arch-review: {...} -->` schema.
type ArchReviewVerdict struct {
	Issue                   int      `json:"issue"`
	Verdict                 string   `json:"verdict"`
	ADRIDs                  []string `json:"adr_ids"`
	SpecDigestSHA256        string   `json:"spec_digest_sha256"`
	ADRDigestSHA256         string   `json:"adr_digest_sha256"`
	ReviewerIdentity        string   `json:"reviewer_identity"`
	BlockingFindings        []string `json:"blocking_findings"`
	ReconsiderationTriggers []string `json:"reconsideration_triggers"`
	ReviewerGroup           string   `json:"reviewer_group,omitempty"`
	SpecAuthorIdentity      string   `json:"spec_author_identity,omitempty"`
	ReviewedAt              string   `json:"reviewed_at,omitempty"`
}

// ArchExemption records an explicit trusted OWNER grandfathering exemption marker.
type ArchExemption struct {
	Issue      int    `json:"issue"`
	Reason     string `json:"reason"`
	ApprovedBy string `json:"approved_by"`
}

// ArchRemediationEnvelope records a strictly standalone trusted
// `<!-- planfi-arch-remediation: {...} -->` control envelope attributing a
// closed non-slice architectural cohesion/remediation issue (ADR-0003).
type ArchRemediationEnvelope struct {
	Issue      int      `json:"issue"`
	Reason     string   `json:"reason"`
	ADRIDs     []string `json:"adr_ids,omitempty"`
	CohesionID string   `json:"cohesion_id,omitempty"`
}

// ArchGateContext supplies runtime state for deterministic trigger/exemption classification.
type ArchGateContext struct {
	OpenPR                  bool
	HasMaterializedChildren bool
	TrustedExemption        *ArchExemption
}

// ArchGateClassification reports whether an issue requires pre-decomposition/pre-build
// architecture approval and the exact machine-readable trigger or exemption codes.
type ArchGateClassification struct {
	Required        bool     `json:"required"`
	TriggerReasons  []string `json:"trigger_reasons,omitempty"`
	ExemptionReason string   `json:"exemption_reason,omitempty"`
}

// ArchApprovalOptions configures digest-bound independent architecture approval validation.
type ArchApprovalOptions struct {
	ADRRootDir              string
	ADRDocuments            map[string]string
	SpecAuthorIdentity      string
	ExpectedReviewerGroup   string
	AllowHumanOwnerOverride bool
	MaxArchReviewAttempts   int
	OpenPR                  bool
	HasMaterializedChildren bool
}

// ArchApprovalError describes a single deterministic architecture-approval failure.
type ArchApprovalError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// ArchApprovalResult is the deterministic validation verdict for an issue's architecture gate.
type ArchApprovalResult struct {
	Issue                   int                 `json:"issue"`
	GateRequired            bool                `json:"gate_required"`
	Approved                bool                `json:"approved"`
	Status                  string              `json:"status"`
	NextStage               string              `json:"next_stage"`
	TriggerReasons          []string            `json:"trigger_reasons,omitempty"`
	ExemptionReason         string              `json:"exemption_reason,omitempty"`
	CurrentSpecDigestSHA256 string              `json:"current_spec_digest_sha256"`
	CurrentADRDigestSHA256  string              `json:"current_adr_digest_sha256"`
	CitedADRIDs             []string            `json:"cited_adr_ids,omitempty"`
	ArchReviewAttempts      int                 `json:"arch_review_attempts"`
	MaxArchReviewAttempts   int                 `json:"max_arch_review_attempts"`
	IgnoredUntrustedReviews int                 `json:"ignored_untrusted_reviews"`
	LatestReview            *ArchReviewVerdict  `json:"latest_review,omitempty"`
	BlockingFindings        []string            `json:"blocking_findings,omitempty"`
	Errors                  []ArchApprovalError `json:"errors,omitempty"`
}

type observedArchReview struct {
	verdict               ArchReviewVerdict
	parseErr              error
	authorAssociation     string
	combinedSpecAndReview bool
	commentID             int64
	createdAt             time.Time
}

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func normalizeCanonicalText(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	lines := strings.Split(s, "\n")
	for i, line := range lines {
		lines[i] = strings.TrimRight(line, " \t")
	}
	start := 0
	for start < len(lines) && lines[start] == "" {
		start++
	}
	end := len(lines)
	for end > start && lines[end-1] == "" {
		end--
	}
	return strings.Join(lines[start:end], "\n")
}

func stripControlMarkers(s string) string {
	return controlMarkerStripRe.ReplaceAllString(s, "")
}

func isExplicitlyTrustedAssociation(assoc string) bool {
	switch strings.ToUpper(strings.TrimSpace(assoc)) {
	case "OWNER", "MEMBER", "COLLABORATOR":
		return true
	default:
		return false
	}
}

func isExplicitlyOwnerAssociation(assoc string) bool {
	return strings.EqualFold(strings.TrimSpace(assoc), "OWNER")
}

// IsDesignatedControlEnvelopeActor defines the designated-actor trust policy
// for standalone `factory-escalation/v1` (`planfi-escalation-provenance`) and
// `factory-adjudication/v1` (`planfi-adjudication`) control envelopes.
//
// Designated actor policy:
//   - Only explicit repository actors whose GitHub author_association satisfies
//     isExplicitlyTrustedAssociation (OWNER, MEMBER, or COLLABORATOR,
//     case-insensitive), matching the factory control-envelope actor contract,
//     are authorized to emit standalone control envelopes excluded from
//     ComputeSpecDigest.
//   - Untrusted or unverified associations (NONE, CONTRIBUTOR,
//     FIRST_TIME_CONTRIBUTOR, FIRST_TIMER, MANNEQUIN, or empty/unknown "") are
//     never accepted as designated control-envelope actors.
func IsDesignatedControlEnvelopeActor(c Comment) bool {
	return isExplicitlyTrustedAssociation(c.AuthorAssociation)
}

func extractSingleHTMLCommentBody(raw string) (string, bool) {
	trimmed := strings.TrimSpace(normalizeCanonicalText(raw))
	if len(trimmed) < len("<!---->") {
		return "", false
	}
	if !strings.HasPrefix(trimmed, "<!--") || !strings.HasSuffix(trimmed, "-->") {
		return "", false
	}
	// Require the entire trimmed comment body to be one single HTML comment
	// with no earlier closing delimiter (rejecting multiple comments or prose
	// sandwiched between HTML comments).
	if strings.Index(trimmed, "-->") != len(trimmed)-len("-->") {
		return "", false
	}
	return strings.TrimSpace(trimmed[len("<!--") : len(trimmed)-len("-->")]), true
}

// ParseEscalationProvenanceEnvelope parses a strictly standalone
// `<!-- planfi-escalation-provenance: {...} -->` HTML comment envelope and
// validates all required `factory-escalation/v1` schema invariants.
func ParseEscalationProvenanceEnvelope(raw string) (EscalationProvenance, error) {
	inner, ok := extractSingleHTMLCommentBody(raw)
	if !ok {
		return EscalationProvenance{}, fmt.Errorf("%w: provenance comment must be a single standalone <!-- planfi-escalation-provenance: {...} --> envelope", ErrInvalidEscalationRecord)
	}
	m := standaloneEscalationProvenancePrefixRe.FindStringSubmatch(inner)
	if len(m) != 2 {
		return EscalationProvenance{}, fmt.Errorf("%w: provenance comment must be a single standalone <!-- planfi-escalation-provenance: {...} --> envelope", ErrInvalidEscalationRecord)
	}
	var rec EscalationProvenance
	if err := json.Unmarshal([]byte(m[1]), &rec); err != nil {
		return EscalationProvenance{}, fmt.Errorf("%w: invalid provenance JSON payload: %v", ErrInvalidEscalationRecord, err)
	}
	if err := ValidateEscalationProvenance(rec); err != nil {
		return EscalationProvenance{}, err
	}
	return rec, nil
}

// ParseArchRemediationEnvelope parses a strictly standalone
// `<!-- planfi-arch-remediation: {...} -->` HTML comment envelope and validates
// all required ADR-0003 remediation envelope invariants (positive issue,
// non-blank reason, valid ADR-NNNN adr_ids, optional COH-[1-9][0-9]* cohesion_id).
func ParseArchRemediationEnvelope(raw string) (ArchRemediationEnvelope, error) {
	inner, ok := extractSingleHTMLCommentBody(raw)
	if !ok {
		return ArchRemediationEnvelope{}, fmt.Errorf("arch remediation comment must be a single standalone <!-- planfi-arch-remediation: {...} --> envelope")
	}
	m := standaloneArchRemediationPrefixRe.FindStringSubmatch(inner)
	if len(m) != 2 {
		return ArchRemediationEnvelope{}, fmt.Errorf("arch remediation comment must be a single standalone <!-- planfi-arch-remediation: {...} --> envelope")
	}
	var env ArchRemediationEnvelope
	if err := json.Unmarshal([]byte(m[1]), &env); err != nil {
		return ArchRemediationEnvelope{}, fmt.Errorf("invalid arch remediation JSON payload: %w", err)
	}
	if err := ValidateArchRemediationEnvelope(env); err != nil {
		return ArchRemediationEnvelope{}, err
	}
	return env, nil
}

// ValidateArchRemediationEnvelope validates an ArchRemediationEnvelope payload
// per ADR-0003 (INV-0003-05).
func ValidateArchRemediationEnvelope(env ArchRemediationEnvelope) error {
	if env.Issue <= 0 {
		return fmt.Errorf("arch remediation envelope issue must be positive, got %d", env.Issue)
	}
	if strings.TrimSpace(env.Reason) == "" {
		return fmt.Errorf("arch remediation envelope reason must be non-blank")
	}
	for _, id := range env.ADRIDs {
		if !strictADRIDRe.MatchString(strings.TrimSpace(id)) {
			return fmt.Errorf("arch remediation envelope contains invalid adr_id %q (expected ADR-NNNN)", id)
		}
	}
	if env.CohesionID != "" && !strictCohesionIDRe.MatchString(strings.TrimSpace(env.CohesionID)) {
		return fmt.Errorf("arch remediation envelope contains invalid cohesion_id %q (expected COH-[1-9][0-9]*)", env.CohesionID)
	}
	return nil
}

// IsStandaloneControlEnvelopeComment reports whether c is a genuine standalone
// `factory-escalation/v1` (`planfi-escalation-provenance`),
// `factory-adjudication/v1` (`planfi-adjudication`), or
// `planfi-arch-remediation/v1` (`planfi-arch-remediation`) control envelope
// posted by a designated repository actor for issueNumber.
//
// Only comments returning true from this predicate are excluded from
// ComputeSpecDigest as standalone control envelopes. Explanatory prose, mixed
// prose+marker comments, fenced code-block examples, multiple HTML comments,
// malformed JSON markers, missing required schema fields, mismatched issue
// numbers, and non-designated actors all return false and remain governed by
// existing spec-author trust rules (preserving INV-0001-05 and INV-0003-05).
func IsStandaloneControlEnvelopeComment(issueNumber int, c Comment) bool {
	if issueNumber <= 0 || !IsDesignatedControlEnvelopeActor(c) {
		return false
	}
	inner, ok := extractSingleHTMLCommentBody(c.Body)
	if !ok {
		return false
	}
	if standaloneEscalationProvenancePrefixRe.MatchString(inner) {
		rec, err := ParseEscalationProvenanceEnvelope(c.Body)
		return err == nil && rec.Issue == issueNumber
	}
	if standaloneAdjudicationPrefixRe.MatchString(inner) {
		env, err := ParseAdjudicationEnvelope(c.Body)
		return err == nil && env.Issue == issueNumber
	}
	if standaloneArchRemediationPrefixRe.MatchString(inner) {
		env, err := ParseArchRemediationEnvelope(c.Body)
		return err == nil && env.Issue == issueNumber
	}
	return false
}

func isExplicitlyTrustedSpecComment(issueNumber int, c Comment) bool {
	if !isTrustedAssociation(c.AuthorAssociation) {
		return false
	}
	if nonSpecCommentRe.MatchString(c.Body) {
		return false
	}
	if IsStandaloneControlEnvelopeComment(issueNumber, c) {
		return false
	}
	return true
}

func sortedCommentsChronological(comments []Comment) []Comment {
	out := append([]Comment(nil), comments...)
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.Before(out[j].CreatedAt)
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// ComputeSpecDigest returns the canonical `planfi-spec-digest/v1` lowercase
// 64-char SHA-256 hex digest over the issue number, normalized title,
// control-marker-stripped body, and chronologically sorted trusted spec comments.
func ComputeSpecDigest(iss Issue) string {
	var b strings.Builder
	b.WriteString("planfi-spec-digest/v1\n")
	fmt.Fprintf(&b, "issue:%d\n", iss.Number)
	fmt.Fprintf(&b, "title:%s\n", strings.TrimSpace(normalizeCanonicalText(iss.Title)))
	b.WriteString("--- body ---\n")
	b.WriteString(normalizeCanonicalText(stripControlMarkers(iss.Body)))
	b.WriteByte('\n')

	idx := 0
	for _, c := range sortedCommentsChronological(iss.Comments) {
		if !isExplicitlyTrustedSpecComment(iss.Number, c) {
			continue
		}
		fmt.Fprintf(&b, "--- spec-comment:%d ---\n", idx)
		b.WriteString(normalizeCanonicalText(c.Body))
		b.WriteByte('\n')
		idx++
	}
	return sha256Hex(b.String())
}

// CanonicalizeADRIDs normalizes, deduplicates, and sorts ADR identifiers.
func CanonicalizeADRIDs(adrIDs []string) []string {
	seen := make(map[string]bool, len(adrIDs))
	out := make([]string, 0, len(adrIDs))
	for _, id := range adrIDs {
		norm := strings.ToUpper(strings.TrimSpace(id))
		if norm == "" || seen[norm] {
			continue
		}
		seen[norm] = true
		out = append(out, norm)
	}
	sort.Strings(out)
	return out
}

// ComputeADRDigest computes the canonical `planfi-adr-digest/v1` lowercase
// 64-char SHA-256 hex digest over the canonicalized ADR IDs and their contents.
// When any cited ADR ID is absent from docs, it returns ("", sortedMissingIDs).
func ComputeADRDigest(adrIDs []string, docs map[string]string) (string, []string) {
	canonical := CanonicalizeADRIDs(adrIDs)
	if len(canonical) == 0 {
		return EmptyADRDigestSHA256, nil
	}

	normDocs := make(map[string]string, len(docs))
	for k, v := range docs {
		normDocs[strings.ToUpper(strings.TrimSpace(k))] = v
	}

	var missing []string
	for _, id := range canonical {
		if _, ok := normDocs[id]; !ok {
			missing = append(missing, id)
		}
	}
	if len(missing) > 0 {
		return "", missing
	}

	var b strings.Builder
	b.WriteString("planfi-adr-digest/v1\n")
	for _, id := range canonical {
		fmt.Fprintf(&b, "--- %s ---\n", id)
		b.WriteString(normalizeCanonicalText(normDocs[id]))
		b.WriteByte('\n')
	}
	return sha256Hex(b.String()), nil
}

// ResolveADRDocuments resolves cited ADR documents from repo files under
// `<opts.ADRRootDir>/docs/adr/`, explicit `opts.ADRDocuments`, and embedded
// `<!-- planfi-adr-draft: ADR-NNNN -->` blocks in trusted issue/spec text.
func ResolveADRDocuments(iss Issue, adrIDs []string, opts ArchApprovalOptions) (docs map[string]string, missing []string, conflicts []string) {
	canonical := CanonicalizeADRIDs(adrIDs)
	docs = make(map[string]string, len(canonical))
	if len(canonical) == 0 {
		return docs, nil, nil
	}

	// Collect embedded drafts from issue body and trusted spec comments (latest wins).
	drafts := extractEmbeddedADRDrafts(iss)

	// Normalize caller-supplied ADRDocuments map.
	explicit := make(map[string]string, len(opts.ADRDocuments))
	for k, v := range opts.ADRDocuments {
		explicit[strings.ToUpper(strings.TrimSpace(k))] = v
	}

	for _, id := range canonical {
		repoContent, hasRepo, repoConflict := loadRepoADRFile(opts.ADRRootDir, id)
		draftContent, hasDraft := drafts[id]
		explicitContent, hasExplicit := explicit[id]

		if repoConflict {
			conflicts = append(conflicts, id)
			continue
		}
		if hasRepo && hasDraft && normalizeCanonicalText(repoContent) != normalizeCanonicalText(draftContent) {
			conflicts = append(conflicts, id)
			continue
		}

		switch {
		case hasExplicit:
			docs[id] = explicitContent
		case hasRepo:
			docs[id] = repoContent
		case hasDraft:
			docs[id] = draftContent
		default:
			missing = append(missing, id)
		}
	}
	return docs, missing, conflicts
}

func extractEmbeddedADRDrafts(iss Issue) map[string]string {
	drafts := make(map[string]string)
	scan := func(text string) {
		for _, m := range adrDraftBlockRe.FindAllStringSubmatch(text, -1) {
			if len(m) != 3 {
				continue
			}
			id := strings.ToUpper(strings.TrimSpace(m[1]))
			if id != "" {
				drafts[id] = normalizeCanonicalText(m[2])
			}
		}
	}
	if iss.Body != "" {
		scan(iss.Body)
	}
	for _, c := range sortedCommentsChronological(iss.Comments) {
		if !isExplicitlyTrustedSpecComment(iss.Number, c) {
			continue
		}
		scan(c.Body)
	}
	return drafts
}

func loadRepoADRFile(rootDir, adrID string) (content string, found bool, conflict bool) {
	rootDir = strings.TrimSpace(rootDir)
	if rootDir == "" {
		return "", false, false
	}
	m := adrIDFormatRe.FindStringSubmatch(strings.ToUpper(strings.TrimSpace(adrID)))
	if len(m) != 2 {
		return "", false, false
	}
	numPrefix := m[1] + "-"
	adrDir := filepath.Join(rootDir, "docs", "adr")
	entries, err := os.ReadDir(adrDir)
	if err != nil {
		return "", false, false
	}
	var matches []string
	for _, ent := range entries {
		if ent.IsDir() {
			continue
		}
		name := ent.Name()
		if strings.HasPrefix(name, numPrefix) && strings.HasSuffix(strings.ToLower(name), ".md") {
			matches = append(matches, filepath.Join(adrDir, name))
		}
	}
	if len(matches) == 0 {
		return "", false, false
	}
	if len(matches) > 1 {
		return "", false, true
	}
	raw, err := os.ReadFile(matches[0])
	if err != nil {
		return "", false, false
	}
	return string(raw), true, false
}

// NormalizeIndependenceGroup maps a model, agent, or human reviewer identity to
// its canonical independence family (matching home-assistant-k3s/factory).
func NormalizeIndependenceGroup(identity string) string {
	s := strings.ToLower(strings.TrimSpace(identity))
	if s == "" {
		return ""
	}
	if s == "human" || s == "human-owner" || strings.HasPrefix(s, "human:") || strings.HasPrefix(s, "human/") {
		return "human-owner"
	}
	if strings.Contains(s, "claude") || strings.Contains(s, "anthropic") {
		return "anthropic-claude"
	}
	if strings.Contains(s, "codex") || strings.Contains(s, "openai") || strings.Contains(s, "gpt-") {
		return "openai-codex"
	}
	if strings.Contains(s, "gemini") || strings.Contains(s, "google") || s == "agy" || strings.HasPrefix(s, "agy/") {
		return "google-gemini"
	}
	if idx := strings.Index(s, "/"); idx > 0 {
		return strings.TrimSpace(s[:idx])
	}
	return s
}

// ResolveArchExemption extracts the latest valid OWNER-authored
// `<!-- planfi-arch-exemption: {...} -->` marker matching iss.Number.
// Untrusted comments and non-OWNER associations are strictly ignored.
func ResolveArchExemption(iss Issue) *ArchExemption {
	var latest *ArchExemption
	for _, c := range sortedCommentsChronological(iss.Comments) {
		if !isExplicitlyOwnerAssociation(c.AuthorAssociation) {
			continue
		}
		for _, m := range archExemptionRe.FindAllStringSubmatch(c.Body, -1) {
			if len(m) != 2 {
				continue
			}
			var ex ArchExemption
			if err := json.Unmarshal([]byte(strings.TrimSpace(m[1])), &ex); err != nil {
				continue
			}
			if ex.Issue != iss.Number || strings.TrimSpace(ex.Reason) == "" {
				continue
			}
			cp := ex
			latest = &cp
		}
	}
	return latest
}

// ResolveArchReviews returns all trusted `<!-- planfi-arch-review: {...} -->`
// verdicts (sorted chronologically) and the count of ignored untrusted reviews.
func ResolveArchReviews(iss Issue) ([]ArchReviewVerdict, int) {
	observed, ignored := resolveObservedArchReviews(iss)
	out := make([]ArchReviewVerdict, 0, len(observed))
	for _, ob := range observed {
		if ob.parseErr == nil {
			out = append(out, ob.verdict)
		}
	}
	return out, ignored
}

func resolveObservedArchReviews(iss Issue) ([]observedArchReview, int) {
	var out []observedArchReview
	ignored := 0
	for _, c := range sortedCommentsChronological(iss.Comments) {
		matches := archReviewMarkerRe.FindAllStringSubmatch(c.Body, -1)
		if len(matches) == 0 {
			continue
		}
		if !isExplicitlyTrustedAssociation(c.AuthorAssociation) {
			ignored += len(matches)
			continue
		}
		combined := specMetaMarkerRe.MatchString(c.Body)
		for _, m := range matches {
			var v ArchReviewVerdict
			err := json.Unmarshal([]byte(strings.TrimSpace(m[1])), &v)
			out = append(out, observedArchReview{
				verdict:               v,
				parseErr:              err,
				authorAssociation:     c.AuthorAssociation,
				combinedSpecAndReview: combined,
				commentID:             c.ID,
				createdAt:             c.CreatedAt,
			})
		}
	}
	return out, ignored
}

// ClassifyArchitectureGate deterministically classifies whether an issue
// requires independent pre-decomposition/pre-build architecture approval.
func ClassifyArchitectureGate(iss Issue, opts ArchGateContext) ArchGateClassification {
	// Explicit exemptions evaluated first.
	if hasLabel(iss.Labels, "incident") {
		return ArchGateClassification{
			Required:        false,
			ExemptionReason: "incident_hotfix",
		}
	}
	exemption := opts.TrustedExemption
	if exemption != nil && (exemption.Issue != iss.Number || strings.TrimSpace(exemption.Reason) == "") {
		exemption = nil
	}
	if exemption == nil {
		exemption = ResolveArchExemption(iss)
	}
	if opts.OpenPR || opts.HasMaterializedChildren || len(iss.SubIssues) > 0 || exemption != nil {
		return ArchGateClassification{
			Required:        false,
			ExemptionReason: "grandfathered_in_flight",
		}
	}
	if ResolveSliceMeta(iss) != nil && !IsCapabilityIssue(iss) && !hasLabel(iss.Labels, LabelArchReviewRequired) {
		return ArchGateClassification{
			Required:        false,
			ExemptionReason: "approved_parent_slice",
		}
	}

	meta := ResolveCapabilityMeta(iss)
	sa := ResolveScopeAssessment(iss)
	posText := extractPositiveSpecText(iss)
	taxRollover := isAnnualTaxYearRollover(iss, posText)

	var triggers []string
	addTrigger := func(code string) {
		triggers = appendUniqueString(triggers, code)
	}

	// Trigger 1: multi_slice_capability
	if isMultiSliceIssue(iss, sa, taxRollover) {
		addTrigger("multi_slice_capability")
	}

	// Trigger 2: explicit_arch_label
	if hasLabel(iss.Labels, LabelArchReviewRequired) || (meta != nil && meta.RequiresDecompositionReview) {
		addTrigger("explicit_arch_label")
	}

	// Trigger 3: storage_migration_or_schema
	if hasStorageTrigger(sa, posText) {
		addTrigger("storage_migration_or_schema")
	}

	// Trigger 4: security_or_trust_boundary
	if hasSecurityTrigger(sa, posText) {
		addTrigger("security_or_trust_boundary")
	}

	// Trigger 5: significant_public_contract
	if hasPublicContractTrigger(sa, posText) {
		addTrigger("significant_public_contract")
	}

	// Trigger 6: cross_domain_architecture
	if hasCrossDomainTrigger(sa, taxRollover) {
		addTrigger("cross_domain_architecture")
	}

	if len(triggers) > 0 {
		return ArchGateClassification{
			Required:       true,
			TriggerReasons: triggers,
		}
	}

	// Default routine-fix exemptions when zero triggers fired.
	if taxRollover {
		return ArchGateClassification{
			Required:        false,
			ExemptionReason: "annual_tax_year_rollover",
		}
	}
	return ArchGateClassification{
		Required:        false,
		ExemptionReason: "routine_single_domain_fix",
	}
}

func isMultiSliceIssue(iss Issue, sa *ScopeAssessment, taxRollover bool) bool {
	if IsCapabilityIssue(iss) || hasLabel(iss.Labels, LabelScopeMultiSlice) || hasLabel(iss.Labels, LabelStageDecompose) {
		return true
	}
	if sa != nil {
		sanitized := *sa
		sanitized.AffectedDomains = nonMetaDomains(sa.AffectedDomains)
		if taxRollover {
			sanitized.JurisdictionRules = false
		}
		cls, _ := AssessScope(sanitized)
		if cls == ScopeMultiSliceCapability {
			return true
		}
	}
	return false
}

func hasStorageTrigger(sa *ScopeAssessment, posText string) bool {
	if sa != nil {
		if sa.StorageMigration {
			return true
		}
		for _, dom := range sa.AffectedDomains {
			d := strings.ToLower(strings.TrimSpace(dom))
			if d == "storage" || d == "migrations" || d == "migration" {
				return true
			}
		}
		for _, c := range sa.NewOrModifiedContracts {
			lc := strings.ToLower(strings.TrimSpace(c))
			if strings.Contains(lc, "storage") || strings.Contains(lc, "migration") || strings.Contains(lc, "household.store") {
				return true
			}
		}
	}
	return matchesPositiveAssertion(posText, storageTextPatterns)
}

func hasSecurityTrigger(sa *ScopeAssessment, posText string) bool {
	if sa != nil {
		if sa.SecurityBoundary {
			return true
		}
		for _, dom := range sa.AffectedDomains {
			d := strings.ToLower(strings.TrimSpace(dom))
			if d == "security" || d == "mcp" {
				return true
			}
			if d == "factorycontrol" && matchesPositiveAssertion(posText, securityTextPatterns) {
				return true
			}
		}
	}
	return matchesPositiveAssertion(posText, securityTextPatterns)
}

func hasPublicContractTrigger(sa *ScopeAssessment, posText string) bool {
	if sa != nil {
		if sa.BreakingContract {
			return true
		}
		if len(sa.NewOrModifiedContracts) >= 2 {
			return true
		}
		for _, c := range sa.NewOrModifiedContracts {
			if matchesPositiveAssertion(c, contractTextPatterns) {
				return true
			}
		}
	}
	return matchesPositiveAssertion(posText, contractTextPatterns)
}

func hasCrossDomainTrigger(sa *ScopeAssessment, taxRollover bool) bool {
	if sa == nil {
		return false
	}
	if sa.MultipleEngines {
		return true
	}
	if len(nonMetaDomains(sa.AffectedDomains)) >= 2 {
		return true
	}
	if sa.JurisdictionRules && !taxRollover {
		return true
	}
	return false
}

func nonMetaDomains(domains []string) []string {
	seen := make(map[string]bool)
	var out []string
	for _, dom := range domains {
		d := strings.ToLower(strings.TrimSpace(dom))
		if d == "" {
			continue
		}
		switch d {
		case "docs", "doc", "tests", "test", "ci", "examples", "example", "release", "releases", "changeset", "changesets":
			continue
		}
		if !seen[d] {
			seen[d] = true
			out = append(out, d)
		}
	}
	return out
}

func isAnnualTaxYearRollover(iss Issue, posText string) bool {
	if hasLabel(iss.Labels, "tax-year-rollover") {
		return true
	}
	for _, pat := range taxRolloverPatterns {
		if pat.MatchString(iss.Title) || pat.MatchString(posText) {
			return true
		}
	}
	return false
}

func extractPositiveSpecText(iss Issue) string {
	var b strings.Builder
	b.WriteString(iss.Title)
	b.WriteByte('\n')
	b.WriteString(stripExcludedSections(stripControlMarkers(iss.Body)))
	for _, c := range sortedCommentsChronological(iss.Comments) {
		if !isExplicitlyTrustedSpecComment(iss.Number, c) {
			continue
		}
		b.WriteByte('\n')
		b.WriteString(stripExcludedSections(c.Body))
	}
	return b.String()
}

func stripExcludedSections(text string) string {
	norm := strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n")
	lines := strings.Split(norm, "\n")
	var kept []string
	excludedLevel := 0
	for _, line := range lines {
		if m := markdownHeadingRe.FindStringSubmatch(strings.TrimSpace(line)); len(m) == 3 {
			level := len(m[1])
			title := m[2]
			if excludedLevel > 0 && level <= excludedLevel {
				excludedLevel = 0
			}
			if excludedLevel == 0 && excludedHeadingRe.MatchString(title) {
				excludedLevel = level
				continue
			}
		}
		if excludedLevel > 0 {
			continue
		}
		if inlineOutOfScopeRe.MatchString(line) {
			continue
		}
		kept = append(kept, line)
	}
	return strings.Join(kept, "\n")
}

func matchesPositiveAssertion(text string, patterns []*regexp.Regexp) bool {
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		for _, clause := range clauseSplitRe.Split(line, -1) {
			clause = strings.TrimSpace(clause)
			if clause == "" {
				continue
			}
			for _, pat := range patterns {
				locs := pat.FindAllStringIndex(clause, -1)
				for _, loc := range locs {
					before := clause[:loc[0]]
					after := clause[loc[1]:]
					if leadingNegationRe.MatchString(before) || trailingNegationRe.MatchString(after) {
						continue
					}
					return true
				}
			}
		}
	}
	return false
}

// ValidateArchApproval deterministically validates whether an issue has a
// trusted, independent, digest-bound architecture approval (or is exempt), and
// computes the next routing stage.
func ValidateArchApproval(iss Issue, opts ArchApprovalOptions) ArchApprovalResult {
	maxAttempts := opts.MaxArchReviewAttempts
	if maxAttempts <= 0 {
		maxAttempts = DefaultMaxArchReviewAttempts
	}

	sa := ResolveScopeAssessment(iss)
	taxRollover := isAnnualTaxYearRollover(iss, extractPositiveSpecText(iss))
	proceedStage := "stage:ready"
	if isMultiSliceIssue(iss, sa, taxRollover) {
		proceedStage = LabelStageDecompose
	}

	currentSpecDigest := ComputeSpecDigest(iss)
	observed, ignoredUntrusted := resolveObservedArchReviews(iss)

	attempts := 0
	for _, ob := range observed {
		if ob.parseErr != nil {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(ob.verdict.Verdict), "REVISE") {
			attempts++
		}
	}

	res := ArchApprovalResult{
		Issue:                   iss.Number,
		CurrentSpecDigestSHA256: currentSpecDigest,
		CurrentADRDigestSHA256:  EmptyADRDigestSHA256,
		ArchReviewAttempts:      attempts,
		MaxArchReviewAttempts:   maxAttempts,
		IgnoredUntrustedReviews: ignoredUntrusted,
	}

	cls := ClassifyArchitectureGate(iss, ArchGateContext{
		OpenPR:                  opts.OpenPR,
		HasMaterializedChildren: opts.HasMaterializedChildren,
	})
	if !cls.Required {
		res.GateRequired = false
		res.Approved = false
		res.Status = "exempt"
		res.ExemptionReason = cls.ExemptionReason
		res.NextStage = proceedStage
		return res
	}

	res.GateRequired = true
	res.TriggerReasons = cls.TriggerReasons

	if len(observed) == 0 {
		res.Status = "missing"
		res.NextStage = LabelStageArchReview
		res.Errors = append(res.Errors, ArchApprovalError{
			Code:    "arch_approval_missing",
			Message: fmt.Sprintf("issue #%d requires independent architecture approval before %s (triggers: %s)", iss.Number, proceedStage, strings.Join(cls.TriggerReasons, ", ")),
		})
		return res
	}

	latest := observed[len(observed)-1]
	if latest.parseErr != nil {
		res.Status = "invalid"
		res.NextStage = LabelStageArchReview
		res.Errors = append(res.Errors, ArchApprovalError{
			Code:    "invalid_review_marker",
			Message: fmt.Sprintf("latest trusted planfi-arch-review marker has invalid JSON: %v", latest.parseErr),
		})
		return res
	}

	v := latest.verdict
	res.LatestReview = &v
	citedIDs := CanonicalizeADRIDs(v.ADRIDs)
	res.CitedADRIDs = citedIDs

	addErr := func(code, msg string) {
		res.Errors = append(res.Errors, ArchApprovalError{Code: code, Message: msg})
	}

	nonStaleErr := false
	staleErr := false

	// Structural & anti-bypass checks.
	if latest.combinedSpecAndReview {
		nonStaleErr = true
		addErr("combined_spec_and_review_comment", "planfi-arch-review marker cannot be combined with spec/capability metadata in the same comment")
	}
	if v.Issue != iss.Number {
		nonStaleErr = true
		addErr("issue_mismatch", fmt.Sprintf("architecture review references issue #%d, expected #%d", v.Issue, iss.Number))
	}

	verdict := strings.ToUpper(strings.TrimSpace(v.Verdict))
	switch verdict {
	case "APPROVE", "REVISE", "NEEDS_HUMAN":
	default:
		nonStaleErr = true
		addErr("invalid_verdict", fmt.Sprintf("invalid architecture review verdict %q (expected APPROVE, REVISE, or NEEDS_HUMAN)", v.Verdict))
	}

	reviewerID := strings.TrimSpace(v.ReviewerIdentity)
	if reviewerID == "" {
		nonStaleErr = true
		addErr("missing_reviewer_identity", "architecture review must include a non-empty reviewer_identity")
	}

	specAuthor := strings.TrimSpace(opts.SpecAuthorIdentity)
	if specAuthor == "" {
		specAuthor = strings.TrimSpace(v.SpecAuthorIdentity)
	}
	if verdict == "APPROVE" && reviewerID != "" && specAuthor != "" {
		if strings.EqualFold(reviewerID, specAuthor) {
			nonStaleErr = true
			addErr("self_approval_same_identity", fmt.Sprintf("reviewer %q cannot self-approve spec authored by %q", reviewerID, specAuthor))
		} else if NormalizeIndependenceGroup(reviewerID) == NormalizeIndependenceGroup(specAuthor) {
			nonStaleErr = true
			addErr("self_approval_same_family", fmt.Sprintf("reviewer %q shares independence group %q with spec author %q", reviewerID, NormalizeIndependenceGroup(reviewerID), specAuthor))
		}
	}

	expectedGroup := strings.TrimSpace(opts.ExpectedReviewerGroup)
	if expectedGroup != "" && reviewerID != "" {
		revGroup := NormalizeIndependenceGroup(reviewerID)
		expGroup := NormalizeIndependenceGroup(expectedGroup)
		humanOverride := opts.AllowHumanOwnerOverride && revGroup == "human-owner" && isExplicitlyOwnerAssociation(latest.authorAssociation)
		if revGroup != expGroup && !humanOverride {
			nonStaleErr = true
			addErr("unexpected_reviewer_group", fmt.Sprintf("reviewer %q (group %q) does not match controller-dispatched expected reviewer group %q", reviewerID, revGroup, expGroup))
		}
	}

	findings := nonEmptyTrimmed(v.BlockingFindings)
	if verdict == "APPROVE" && len(findings) > 0 {
		nonStaleErr = true
		addErr("approve_with_blocking_findings", fmt.Sprintf("APPROVE verdict cannot include %d blocking finding(s)", len(findings)))
	}
	if verdict == "REVISE" && len(findings) == 0 {
		nonStaleErr = true
		addErr("revise_without_blocking_findings", "REVISE verdict must specify at least one blocking finding")
	}

	// Resolve cited ADR contents and compute current ADR digest.
	adrDocs, missingADRs, conflictingADRs := ResolveADRDocuments(iss, citedIDs, opts)
	if len(conflictingADRs) > 0 {
		nonStaleErr = true
		res.CurrentADRDigestSHA256 = ""
		addErr("conflicting_adr_draft", fmt.Sprintf("conflicting ADR content between docs/adr/ and embedded planfi-adr-draft for %s", strings.Join(conflictingADRs, ", ")))
	}
	if len(missingADRs) > 0 {
		nonStaleErr = true
		res.CurrentADRDigestSHA256 = ""
		addErr("missing_adr_content", fmt.Sprintf("cannot resolve content for cited ADR(s): %s", strings.Join(missingADRs, ", ")))
	}
	if len(conflictingADRs) == 0 && len(missingADRs) == 0 {
		adrDigest, _ := ComputeADRDigest(citedIDs, adrDocs)
		res.CurrentADRDigestSHA256 = adrDigest
	}

	// Digest freshness checks.
	reviewedSpecDigest := strings.ToLower(strings.TrimSpace(v.SpecDigestSHA256))
	reviewedADRDigest := strings.ToLower(strings.TrimSpace(v.ADRDigestSHA256))
	if verdict == "APPROVE" {
		if reviewedSpecDigest != currentSpecDigest {
			staleErr = true
			addErr("stale_spec_digest", fmt.Sprintf("approval spec_digest_sha256 %q does not match current spec digest %q", v.SpecDigestSHA256, currentSpecDigest))
		}
		if res.CurrentADRDigestSHA256 != "" && reviewedADRDigest != res.CurrentADRDigestSHA256 {
			staleErr = true
			addErr("stale_adr_digest", fmt.Sprintf("approval adr_digest_sha256 %q does not match current ADR digest %q", v.ADRDigestSHA256, res.CurrentADRDigestSHA256))
		}
	}

	if nonStaleErr {
		res.Approved = false
		res.Status = "invalid"
		res.NextStage = LabelStageArchReview
		return res
	}
	if staleErr {
		res.Approved = false
		res.Status = "stale"
		res.NextStage = LabelStageArchReview
		return res
	}

	switch verdict {
	case "APPROVE":
		res.Approved = true
		res.Status = "approved"
		res.NextStage = proceedStage
		return res
	case "REVISE":
		res.BlockingFindings = findings
		if res.ArchReviewAttempts >= res.MaxArchReviewAttempts {
			res.Approved = false
			res.Status = "needs_human"
			res.NextStage = "needs-human"
			return res
		}
		// If spec has already been updated after the REVISE verdict, route back to arch-review.
		if reviewedSpecDigest != "" && reviewedSpecDigest != currentSpecDigest {
			res.Approved = false
			res.Status = "stale"
			res.NextStage = LabelStageArchReview
			addErr("stale_spec_digest", fmt.Sprintf("REVISE verdict spec_digest_sha256 %q is superseded by revised spec digest %q; re-run architecture review", v.SpecDigestSHA256, currentSpecDigest))
			return res
		}
		res.Approved = false
		res.Status = "revise"
		res.NextStage = "stage:spec"
		return res
	case "NEEDS_HUMAN":
		res.BlockingFindings = findings
		res.Approved = false
		res.Status = "needs_human"
		res.NextStage = "needs-human"
		return res
	default:
		res.Approved = false
		res.Status = "invalid"
		res.NextStage = LabelStageArchReview
		return res
	}
}

func nonEmptyTrimmed(list []string) []string {
	var out []string
	for _, s := range list {
		s = strings.TrimSpace(s)
		if s != "" {
			out = append(out, s)
		}
	}
	return out
}

func archApprovalToDecompError(ar ArchApprovalResult) DecompositionError {
	for _, e := range ar.Errors {
		if e.Code == "self_approval_same_identity" || e.Code == "self_approval_same_family" {
			return DecompositionError{
				Code:    "arch_approval_self_approved",
				Message: e.Message,
			}
		}
	}
	msg := ""
	if len(ar.Errors) > 0 {
		msg = ar.Errors[0].Message
	}
	switch ar.Status {
	case "missing":
		if msg == "" {
			msg = fmt.Sprintf("capability #%d is missing required independent architecture approval", ar.Issue)
		}
		return DecompositionError{Code: "arch_approval_missing", Message: msg}
	case "stale":
		if msg == "" {
			msg = fmt.Sprintf("capability #%d architecture approval is stale and must be re-approved for current spec/ADR digest", ar.Issue)
		}
		return DecompositionError{Code: "arch_approval_stale", Message: msg}
	case "revise":
		return DecompositionError{
			Code:    "arch_approval_rejected",
			Message: fmt.Sprintf("capability #%d architecture review returned REVISE (%s)", ar.Issue, strings.Join(ar.BlockingFindings, "; ")),
		}
	case "needs_human":
		return DecompositionError{
			Code:    "arch_approval_needs_human",
			Message: fmt.Sprintf("capability #%d architecture review requires human decision (status=needs_human, attempts=%d/%d)", ar.Issue, ar.ArchReviewAttempts, ar.MaxArchReviewAttempts),
		}
	default:
		if msg == "" {
			msg = fmt.Sprintf("capability #%d architecture approval is invalid", ar.Issue)
		}
		return DecompositionError{Code: "arch_approval_invalid", Message: msg}
	}
}

func hasExistingChildrenForParent(parentNumber int, existingIssues []Issue) bool {
	if parentNumber <= 0 {
		return false
	}
	prefix := fmt.Sprintf("cap-%d:", parentNumber)
	for _, iss := range existingIssues {
		if iss.Number == parentNumber {
			continue
		}
		if sm := ResolveSliceMeta(iss); sm != nil {
			if sm.ParentCapability == parentNumber || strings.HasPrefix(sm.SliceKey, prefix) {
				return true
			}
		}
	}
	return false
}

// HasOpenTrustedPRForIssue reports whether snap contains an open trusted PR linked to issueNumber.
func HasOpenTrustedPRForIssue(snap Snapshot, issueNumber int) bool {
	if issueNumber <= 0 {
		return false
	}
	openPRs := mapOpenPRsByIssue(snap.PullRequests, snap.Repository)
	return openPRs[issueNumber] != nil
}

// HasMaterializedChildrenForIssue reports whether snap contains any child slice issue for issueNumber.
func HasMaterializedChildrenForIssue(snap Snapshot, issueNumber int) bool {
	return hasExistingChildrenForParent(issueNumber, snap.Issues)
}
