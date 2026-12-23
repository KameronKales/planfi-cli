package factorycontrol

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

var (
	strictADRIDRe       = regexp.MustCompile(`^ADR-([0-9]{4})$`)
	strictInvIDRe       = regexp.MustCompile(`^INV-([0-9]{4})-([0-9]{2})$`)
	sha256Hex64Re       = regexp.MustCompile(`^[0-9a-f]{64}$`)
	adrMetaADRIDRe      = regexp.MustCompile(`(?im)^\s*[-*]\s*\*\*ADR-ID:\*\*\s*(.+?)\s*$`)
	adrMetaStatusRe     = regexp.MustCompile(`(?im)^\s*[-*]\s*\*\*Status:\*\*\s*(.+?)\s*$`)
	adrMetaInvariantsRe = regexp.MustCompile(`(?im)^\s*[-*]\s*\*\*Invariants:\*\*\s*(.+?)\s*$`)
	adrExplicitInvHdrRe = regexp.MustCompile(`(?i)^(?:\d+\.\s+)?explicit\s+invariants\b`)
)

// ADRMetadata holds the canonical metadata extracted from an ADR Markdown file
// or embedded planfi-adr-draft block.
type ADRMetadata struct {
	ADRID      string   `json:"adr_id"`
	Status     string   `json:"status"`
	Invariants []string `json:"invariants,omitempty"`
}

// ParseADRMetadata extracts canonical ADR-ID, Status, and ADR-scoped
// INV-NNNN-XX invariants from an ADR Markdown document.
//
// Invariants are scoped to the ADR's own 4-digit number NNNN and extracted
// from both the canonical `- **Invariants:** ...` metadata line and the
// `## 7. Explicit Invariants` / `## Explicit Invariants` section so prose
// cross-references to other ADRs never produce false positives.
func ParseADRMetadata(adrID, content string) ADRMetadata {
	norm := strings.ReplaceAll(strings.ReplaceAll(content, "\r\n", "\n"), "\r", "\n")

	resolvedID := strings.ToUpper(strings.TrimSpace(adrID))
	if m := adrMetaADRIDRe.FindStringSubmatch(norm); len(m) == 2 {
		parsedID := strings.ToUpper(cleanADRHeaderValue(m[1]))
		if resolvedID == "" {
			resolvedID = parsedID
		}
	}

	status := ""
	if m := adrMetaStatusRe.FindStringSubmatch(norm); len(m) == 2 {
		status = cleanADRHeaderValue(m[1])
	}

	meta := ADRMetadata{
		ADRID:  resolvedID,
		Status: status,
	}

	idMatch := strictADRIDRe.FindStringSubmatch(resolvedID)
	if len(idMatch) != 2 {
		return meta
	}
	ownNum := idMatch[1]
	ownInvRe := regexp.MustCompile(`\bINV-` + ownNum + `-[0-9]{2}\b`)

	seen := make(map[string]bool)
	addInvMatches := func(text string) {
		for _, match := range ownInvRe.FindAllString(strings.ToUpper(text), -1) {
			if !seen[match] {
				seen[match] = true
				meta.Invariants = append(meta.Invariants, match)
			}
		}
	}

	// 1. Canonical metadata header line `- **Invariants:** ...`.
	for _, m := range adrMetaInvariantsRe.FindAllStringSubmatch(norm, -1) {
		if len(m) == 2 {
			addInvMatches(m[1])
		}
	}

	// 2. Section `## 7. Explicit Invariants` or `## Explicit Invariants`.
	lines := strings.Split(norm, "\n")
	inInvSection := false
	sectionLevel := 0
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if hm := markdownHeadingRe.FindStringSubmatch(trimmed); len(hm) == 3 {
			level := len(hm[1])
			title := strings.TrimSpace(hm[2])
			if inInvSection && level <= sectionLevel {
				inInvSection = false
			}
			if !inInvSection && adrExplicitInvHdrRe.MatchString(title) {
				inInvSection = true
				sectionLevel = level
				continue
			}
		}
		if inInvSection {
			addInvMatches(line)
		}
	}

	sort.Strings(meta.Invariants)
	return meta
}

func cleanADRHeaderValue(v string) string {
	v = strings.TrimSpace(v)
	v = strings.Trim(v, "`")
	return strings.TrimSpace(v)
}

func isSupersededOrDeadADRStatus(status string) bool {
	s := strings.ToLower(cleanADRHeaderValue(status))
	return strings.HasPrefix(s, "superseded") ||
		strings.HasPrefix(s, "deprecated") ||
		strings.HasPrefix(s, "rejected")
}

// resolveExpectedApprovedADRs returns the deduplicated, sorted list of expected
// ADR-NNNN IDs from opts.ExpectedADRIDs, the latest explicitly trusted
// (OWNER|MEMBER|COLLABORATOR) APPROVE planfi-arch-review with non-empty adr_ids,
// and CapabilityMeta.ApprovedADRIDs, along with any malformed IDs and the
// trusted approval's fallback ADR digest.
func resolveExpectedApprovedADRs(parent Issue, meta *CapabilityMeta, opts CompletenessValidationOptions) (validIDs []string, malformedIDs []string, fallbackDigest string) {
	seenValid := make(map[string]bool)
	seenMalformed := make(map[string]bool)
	addRaw := func(raw string) {
		norm := strings.ToUpper(strings.TrimSpace(raw))
		if norm == "" {
			return
		}
		if strictADRIDRe.MatchString(norm) {
			if !seenValid[norm] {
				seenValid[norm] = true
				validIDs = append(validIDs, norm)
			}
			return
		}
		if !seenMalformed[norm] {
			seenMalformed[norm] = true
			malformedIDs = append(malformedIDs, norm)
		}
	}

	for _, id := range opts.ExpectedADRIDs {
		addRaw(id)
	}

	// Reuse #1033 ResolveArchReviews (strict OWNER|MEMBER|COLLABORATOR trust filter).
	reviews, _ := ResolveArchReviews(parent)
	for i := len(reviews) - 1; i >= 0; i-- {
		v := reviews[i]
		if v.Issue != 0 && parent.Number != 0 && v.Issue != parent.Number {
			continue
		}
		if !strings.EqualFold(strings.TrimSpace(v.Verdict), "APPROVE") {
			continue
		}
		if len(v.ADRIDs) == 0 {
			continue
		}
		for _, id := range v.ADRIDs {
			addRaw(id)
		}
		if d := strings.ToLower(strings.TrimSpace(v.ADRDigestSHA256)); sha256Hex64Re.MatchString(d) {
			fallbackDigest = d
		}
		break
	}

	if meta != nil {
		for _, id := range meta.ApprovedADRIDs {
			addRaw(id)
		}
	}

	sort.Strings(validIDs)
	sort.Strings(malformedIDs)
	return validIDs, malformedIDs, fallbackDigest
}

// extractStrictTrustedADRDrafts extracts embedded `<!-- planfi-adr-draft: ADR-NNNN -->`
// blocks from the issue body and strictly trusted (OWNER|MEMBER|COLLABORATOR) comments only.
func extractStrictTrustedADRDrafts(iss Issue) map[string]string {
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
		if !isExplicitlyTrustedAssociation(c.AuthorAssociation) {
			continue
		}
		scan(c.Body)
	}
	return drafts
}

func loadADRFileFromDir(adrDir, adrID string) (content string, found bool, conflict bool) {
	adrDir = strings.TrimSpace(adrDir)
	if adrDir == "" {
		return "", false, false
	}
	m := strictADRIDRe.FindStringSubmatch(strings.ToUpper(strings.TrimSpace(adrID)))
	if len(m) != 2 {
		return "", false, false
	}
	numPrefix := m[1] + "-"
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

// resolveCompletenessADRDocuments resolves governed ADR documents from explicit
// opts.ADRDocuments, opts.ADRDir (or filepath.Join(opts.ADRRootDir, "docs", "adr")),
// and strictly trusted embedded planfi-adr-draft blocks, detecting conflicts
// between disk files and embedded drafts. hasOverride is true when at least one
// governed ADR was resolved from opts.ADRDocuments or disk (rather than purely
// from embedded planfi-adr-draft blocks).
func resolveCompletenessADRDocuments(parent Issue, adrIDs []string, opts CompletenessValidationOptions) (docs map[string]string, missing []string, conflicts []string, hasOverride bool) {
	canonical := CanonicalizeADRIDs(adrIDs)
	docs = make(map[string]string, len(canonical))
	if len(canonical) == 0 {
		return docs, nil, nil, false
	}

	adrDir := strings.TrimSpace(opts.ADRDir)
	if adrDir == "" && strings.TrimSpace(opts.ADRRootDir) != "" {
		adrDir = filepath.Join(strings.TrimSpace(opts.ADRRootDir), "docs", "adr")
	}

	drafts := extractStrictTrustedADRDrafts(parent)
	explicit := make(map[string]string, len(opts.ADRDocuments))
	for k, v := range opts.ADRDocuments {
		explicit[strings.ToUpper(strings.TrimSpace(k))] = v
	}

	for _, id := range canonical {
		repoContent, hasRepo, repoConflict := loadADRFileFromDir(adrDir, id)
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
			hasOverride = true
		case hasRepo:
			docs[id] = repoContent
			hasOverride = true
		case hasDraft:
			docs[id] = draftContent
		default:
			missing = append(missing, id)
		}
	}
	sort.Strings(missing)
	sort.Strings(conflicts)
	return docs, missing, conflicts, hasOverride
}

func checkCategoryByNormID(checks []ArchitecturalCheckEvidence) map[string]string {
	m := make(map[string]string, len(checks))
	for _, chk := range checks {
		normID := strings.ToUpper(strings.TrimSpace(chk.ID))
		cat := strings.ToLower(strings.TrimSpace(chk.Category))
		if normID != "" && cat != "" {
			if _, exists := m[normID]; !exists {
				m[normID] = cat
			}
		}
	}
	return m
}

func effectiveGapCategory(g BlockingGap, checkCats map[string]string) string {
	normCrit := strings.ToUpper(strings.TrimSpace(g.Criterion))
	if normCrit != "" {
		if chkCat, ok := checkCats[normCrit]; ok {
			if chkCat == ArchCheckCategoryADRInvariant || chkCat == ArchCheckCategoryTrustBoundary {
				return chkCat
			}
			if strings.TrimSpace(g.Category) == "" {
				return chkCat
			}
		}
	}
	if cat := strings.ToLower(strings.TrimSpace(g.Category)); cat != "" {
		return cat
	}
	if strictInvIDRe.MatchString(normCrit) {
		return ArchCheckCategoryADRInvariant
	}
	return ""
}

func isNonDowngradableGap(g BlockingGap) bool {
	cat := strings.ToLower(strings.TrimSpace(g.Category))
	if cat == ArchCheckCategoryADRInvariant || cat == ArchCheckCategoryTrustBoundary {
		return true
	}
	return strictInvIDRe.MatchString(strings.ToUpper(strings.TrimSpace(g.Criterion)))
}

func isNonDowngradableGapWithChecks(g BlockingGap, checkCats map[string]string) bool {
	if isNonDowngradableGap(g) {
		return true
	}
	if normCrit := strings.ToUpper(strings.TrimSpace(g.Criterion)); normCrit != "" {
		chkCat := checkCats[normCrit]
		if chkCat == ArchCheckCategoryADRInvariant || chkCat == ArchCheckCategoryTrustBoundary {
			return true
		}
	}
	return false
}

func sanitizeSliceKeyToken(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	if s == "" {
		return ""
	}
	var b strings.Builder
	prevDash := false
	for _, r := range s {
		isValid := (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' || r == '-'
		if isValid {
			if r == '-' {
				if prevDash {
					continue
				}
				prevDash = true
			} else {
				prevDash = false
			}
			b.WriteRune(r)
		} else if !prevDash {
			b.WriteByte('-')
			prevDash = true
		}
	}
	return strings.Trim(b.String(), "-")
}

func buildCorrectiveSliceKey(parentNumber int, cat, crit string, attempt int, disambiguator string) string {
	token := sanitizeSliceKeyToken(crit)
	if token == "" {
		token = "gap"
	}
	normCrit := strings.ToLower(strings.TrimSpace(crit))
	suffix := ""
	if disambiguator != "" {
		suffix = "-" + disambiguator
	} else if normCrit != token {
		// Lossy sanitization (e.g. "EXT/SDK" vs "EXT-SDK") gets a stable
		// deterministic disambiguator while ordinary IDs keep exact clean keys.
		suffix = "-" + sha256Hex("planfi-slice-key-token/v1\n" + normCrit)[:8]
	}

	switch cat {
	case "", "ac":
		return fmt.Sprintf("cap-%d:fix-%s%s-v%d", parentNumber, token, suffix, attempt)
	case ArchCheckCategoryADRInvariant:
		if strings.HasPrefix(token, "inv-") {
			return fmt.Sprintf("cap-%d:fix-%s%s-v%d", parentNumber, token, suffix, attempt)
		}
		return fmt.Sprintf("cap-%d:fix-inv-%s%s-v%d", parentNumber, token, suffix, attempt)
	case ArchCheckCategoryCrossDomainComposition, ArchCheckCategoryExtensionUseCase, ArchCheckCategoryTrustBoundary:
		return fmt.Sprintf("cap-%d:fix-arch-%s%s-v%d", parentNumber, token, suffix, attempt)
	default:
		return fmt.Sprintf("cap-%d:fix-%s%s-v%d", parentNumber, token, suffix, attempt)
	}
}

func adrAmendmentEscalationReason(capabilityIssue int, report CompletenessReport) string {
	checkCats := checkCategoryByNormID(report.ArchitecturalChecks)
	var refs []string
	seen := make(map[string]bool)
	for _, g := range report.BlockingGaps {
		if strings.EqualFold(strings.TrimSpace(g.Severity), "non_blocking") && !isNonDowngradableGapWithChecks(g, checkCats) {
			continue
		}
		if !strings.EqualFold(strings.TrimSpace(g.RemediationAction), RemediationADRAmendment) {
			continue
		}
		ref := strings.TrimSpace(g.Criterion)
		adr := strings.ToUpper(strings.TrimSpace(g.ADRID))
		if adr != "" && ref != "" {
			ref = fmt.Sprintf("%s (%s)", ref, adr)
		} else if adr != "" {
			ref = adr
		} else if ref == "" {
			ref = "unnamed-architectural-gap"
		}
		if !seen[ref] {
			seen[ref] = true
			refs = append(refs, ref)
		}
	}
	if len(refs) == 0 {
		return ""
	}
	sort.Strings(refs)
	return fmt.Sprintf("capability #%d has blocking architectural violation(s) requiring an Accepted ADR amendment (%s); autonomous code slices cannot modify Accepted ADRs (INV-0000-02)", capabilityIssue, strings.Join(refs, ", "))
}
