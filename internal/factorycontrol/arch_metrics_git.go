package factorycontrol

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	defaultOpsDir            = "cli"
	defaultOpsFilePattern    = "ops*.go"
	defaultMigrationsDir     = "internal/storage"
	defaultMigrationFileRe   = `^\d{3}\.sql$`
	defaultADRDir            = "docs/adr"
	defaultPlanningDir       = "planning"
	defaultBannedDeclPattern = `(?i)^pre[a-z0-9_]*overalldigest$`
)

var adrFileNameRe = regexp.MustCompile(`^(\d{4})-.*\.md$`)
var releaseTagNameRe = regexp.MustCompile(`^v[0-9]`)

type normalizedGitContractOptions struct {
	since            time.Time
	until            time.Time
	window           ArchMetricsWindow
	maxCommits       int
	shippedAnchorRef string
	opsDir           string
	opsFilePattern   string
	migrationsDir    string
	migrationFileRe  *regexp.Regexp
	adrDir           string
}

type gitCommitEntry struct {
	sha         string
	committedAt time.Time
}

type gitOpsTreeSnapshot struct {
	sigs  map[string]OpContractSignature
	files map[string]string
}

// CollectGitContractWindow performs a strictly read-only, bounded local-Git
// collection of public operation contract churn, shipped migration rework,
// rename-only op moves, and ADR revisions within (Since, Until] (ADR-0003).
//
// It never mutates the working tree or Git index, honors configurable
// repository layout paths defaulting to PlanFi's layout, resolves
// shipped_anchor_sha deterministically across 4 modes (explicit_ref ->
// latest_release_tag_before_since -> window_start_parent -> empty_repo), and
// emits privacy-safe factory-git-contract-window/v1 data with zero author
// emails, commit prose, or raw diffs.
func CollectGitContractWindow(repoRoot string, opts GitContractWindowOptions) (GitContractWindow, error) {
	root, err := validateExistingDir(repoRoot, "repoRoot")
	if err != nil {
		return GitContractWindow{}, err
	}

	cfg, err := normalizeGitContractWindowOptions(opts)
	if err != nil {
		return GitContractWindow{}, err
	}

	if _, err := runGitReadOnly(root, "rev-parse", "--git-dir"); err != nil {
		return GitContractWindow{}, fmt.Errorf("not a valid git repository %q: %w", repoRoot, err)
	}

	headSHA, hasHead, err := resolveGitHead(root)
	if err != nil {
		return GitContractWindow{}, err
	}

	anchorRef, anchorSHA, anchorSource, err := resolveShippedAnchor(root, cfg, headSHA, hasHead)
	if err != nil {
		return GitContractWindow{}, err
	}

	shippedOps := make(map[string]OpContractSignature)
	shippedMigrations := make(map[string]string)
	shippedADRs := make(map[string]string)
	if anchorSHA != "" {
		opsSnap, err := snapshotGitOpsAtRef(root, anchorSHA, cfg.opsDir, cfg.opsFilePattern)
		if err != nil {
			return GitContractWindow{}, fmt.Errorf("snapshot shipped ops at %s: %w", anchorSHA, err)
		}
		shippedOps = opsSnap.sigs

		shippedMigrations, err = snapshotGitMigrationsAtRef(root, anchorSHA, cfg.migrationsDir, cfg.migrationFileRe)
		if err != nil {
			return GitContractWindow{}, fmt.Errorf("snapshot shipped migrations at %s: %w", anchorSHA, err)
		}

		shippedADRs, err = snapshotGitADRsAtRef(root, anchorSHA, cfg.adrDir)
		if err != nil {
			return GitContractWindow{}, fmt.Errorf("snapshot shipped ADRs at %s: %w", anchorSHA, err)
		}
	}

	result := GitContractWindow{
		Schema:              FactoryGitContractWindowSchemaV1,
		Window:              cfg.window,
		ShippedAnchorRef:    anchorRef,
		ShippedAnchorSHA:    anchorSHA,
		ShippedAnchorSource: anchorSource,
		MaxCommits:          cfg.maxCommits,
		ShippedOps:          shippedOps,
		ShippedMigrations:   shippedMigrations,
	}

	if !hasHead {
		return result, nil
	}

	commits, truncated, err := listBoundedWindowCommits(root, headSHA, cfg.since, cfg.until, cfg.maxCommits)
	if err != nil {
		return GitContractWindow{}, err
	}
	if truncated {
		result.CommitsTruncated = true
		result.CommitsAnalyzed = cfg.maxCommits
		return result, nil
	}
	result.CommitsAnalyzed = len(commits)

	opsCache := make(map[string]gitOpsTreeSnapshot)
	migsCache := make(map[string]map[string]string)
	adrsCache := make(map[string]map[string]string)

	getOps := func(ref string) (gitOpsTreeSnapshot, error) {
		if ref == "" {
			return gitOpsTreeSnapshot{
				sigs:  map[string]OpContractSignature{},
				files: map[string]string{},
			}, nil
		}
		if cached, ok := opsCache[ref]; ok {
			return cached, nil
		}
		snap, err := snapshotGitOpsAtRef(root, ref, cfg.opsDir, cfg.opsFilePattern)
		if err != nil {
			return gitOpsTreeSnapshot{}, err
		}
		opsCache[ref] = snap
		return snap, nil
	}

	getMigs := func(ref string) (map[string]string, error) {
		if ref == "" {
			return map[string]string{}, nil
		}
		if cached, ok := migsCache[ref]; ok {
			return cached, nil
		}
		snap, err := snapshotGitMigrationsAtRef(root, ref, cfg.migrationsDir, cfg.migrationFileRe)
		if err != nil {
			return nil, err
		}
		migsCache[ref] = snap
		return snap, nil
	}

	getADRs := func(ref string) (map[string]string, error) {
		if ref == "" {
			return map[string]string{}, nil
		}
		if cached, ok := adrsCache[ref]; ok {
			return cached, nil
		}
		snap, err := snapshotGitADRsAtRef(root, ref, cfg.adrDir)
		if err != nil {
			return nil, err
		}
		adrsCache[ref] = snap
		return snap, nil
	}

	addedOpsSet := make(map[string]bool)
	modifiedShippedSet := make(map[string]bool)
	deprecatedAddedSet := make(map[string]bool)
	migReworkCommits := 0
	renameOnlyMoves := 0
	adrRevisionCommits := 0

	for _, c := range commits {
		changedPaths, err := listCommitChangedPaths(root, c.sha)
		if err != nil {
			return GitContractWindow{}, fmt.Errorf("diff-tree %s: %w", c.sha, err)
		}

		touchedOps := false
		touchedMigs := false
		touchedADRs := false
		for _, p := range changedPaths {
			if !touchedOps && pathMatchesDirectDirFile(p, cfg.opsDir, func(base string) bool {
				return matchesOpsFileName(base, cfg.opsFilePattern)
			}) {
				touchedOps = true
			}
			if !touchedMigs && pathMatchesDirectDirFile(p, cfg.migrationsDir, cfg.migrationFileRe.MatchString) {
				touchedMigs = true
			}
			if !touchedADRs && pathMatchesDirectDirFile(p, cfg.adrDir, adrFileNameRe.MatchString) {
				touchedADRs = true
			}
		}
		if !touchedOps && !touchedMigs && !touchedADRs {
			continue
		}

		parentSHA, err := resolveFirstParentSHA(root, c.sha)
		if err != nil {
			return GitContractWindow{}, fmt.Errorf("resolve parent of %s: %w", c.sha, err)
		}

		summary := GitContractCommitSummary{
			SHA:         c.sha,
			CommittedAt: c.committedAt,
		}

		if touchedOps {
			parentOps, err := getOps(parentSHA)
			if err != nil {
				return GitContractWindow{}, fmt.Errorf("snapshot ops at parent %s: %w", parentSHA, err)
			}
			currOps, err := getOps(c.sha)
			if err != nil {
				return GitContractWindow{}, fmt.Errorf("snapshot ops at %s: %w", c.sha, err)
			}

			var added, modified, deprecatedAdded []string

			for name, currSig := range currOps.sigs {
				parentSig, existedInParent := parentOps.sigs[name]
				_, wasShipped := shippedOps[name]
				if !existedInParent {
					if !wasShipped {
						if currSig.Deprecated {
							deprecatedAdded = append(deprecatedAdded, name)
							deprecatedAddedSet[name] = true
						} else {
							added = append(added, name)
							addedOpsSet[name] = true
						}
					}
				} else if !wasShipped && !parentSig.Deprecated && currSig.Deprecated {
					deprecatedAdded = append(deprecatedAdded, name)
					deprecatedAddedSet[name] = true
				}
			}

			for name, shippedSig := range shippedOps {
				parentSig, inParent := parentOps.sigs[name]
				currSig, inCurr := currOps.sigs[name]
				switch {
				case inParent && !inCurr:
					modified = append(modified, name)
					modifiedShippedSet[name] = true
				case !inParent && inCurr && currSig != shippedSig:
					modified = append(modified, name)
					modifiedShippedSet[name] = true
				case inParent && inCurr && currSig != parentSig && currSig != shippedSig:
					modified = append(modified, name)
					modifiedShippedSet[name] = true
				}
			}

			sort.Strings(added)
			sort.Strings(modified)
			sort.Strings(deprecatedAdded)
			summary.AddedOps = added
			summary.ModifiedShippedOps = modified
			summary.DeprecatedOpsAdded = deprecatedAdded

			if opSignatureMapsEqual(parentOps.sigs, currOps.sigs) && !stringMapsEqual(parentOps.files, currOps.files) {
				summary.RenameOnlyOpsMove = true
				renameOnlyMoves++
			}
		}

		if touchedMigs && len(shippedMigrations) > 0 {
			parentMigs, err := getMigs(parentSHA)
			if err != nil {
				return GitContractWindow{}, fmt.Errorf("snapshot migrations at parent %s: %w", parentSHA, err)
			}
			currMigs, err := getMigs(c.sha)
			if err != nil {
				return GitContractWindow{}, fmt.Errorf("snapshot migrations at %s: %w", c.sha, err)
			}

			var reworked []string
			for migFile := range shippedMigrations {
				parentHash, inParent := parentMigs[migFile]
				currHash, inCurr := currMigs[migFile]
				if inParent && (!inCurr || currHash != parentHash) {
					reworked = append(reworked, migFile)
				}
			}
			sort.Strings(reworked)
			if len(reworked) > 0 {
				summary.ReworkedMigrations = reworked
				migReworkCommits++
			}
		}

		if touchedADRs && len(shippedADRs) > 0 {
			parentADRs, err := getADRs(parentSHA)
			if err != nil {
				return GitContractWindow{}, fmt.Errorf("snapshot ADRs at parent %s: %w", parentSHA, err)
			}
			currADRs, err := getADRs(c.sha)
			if err != nil {
				return GitContractWindow{}, fmt.Errorf("snapshot ADRs at %s: %w", c.sha, err)
			}

			var revised []string
			for adrID := range shippedADRs {
				parentHash, inParent := parentADRs[adrID]
				currHash, inCurr := currADRs[adrID]
				if inParent && (!inCurr || currHash != parentHash) {
					revised = append(revised, adrID)
				}
			}
			sort.Strings(revised)
			if len(revised) > 0 {
				summary.RevisedADRs = revised
				adrRevisionCommits++
			}
		}

		if len(summary.AddedOps) > 0 ||
			len(summary.ModifiedShippedOps) > 0 ||
			len(summary.DeprecatedOpsAdded) > 0 ||
			len(summary.ReworkedMigrations) > 0 ||
			len(summary.RevisedADRs) > 0 ||
			summary.RenameOnlyOpsMove {
			result.Commits = append(result.Commits, summary)
		}
	}

	result.AdditiveOpsCount = len(addedOpsSet)
	result.ModifiedShippedOpsCount = len(modifiedShippedSet)
	result.DeprecatedOpsAddedCount = len(deprecatedAddedSet)
	result.MigrationReworkCommitsCount = migReworkCommits
	result.RenameOnlyOpsMovesCount = renameOnlyMoves
	result.ADRRevisionsCount = adrRevisionCommits

	return result, nil
}

func normalizeGitContractWindowOptions(opts GitContractWindowOptions) (normalizedGitContractOptions, error) {
	maxCommits := opts.MaxCommits
	if maxCommits == 0 {
		maxCommits = DefaultGitContractMaxCommits
	}
	if maxCommits < 1 || maxCommits > MaxGitContractMaxCommits {
		return normalizedGitContractOptions{}, fmt.Errorf("max_commits must be in 1..%d, got %d", MaxGitContractMaxCommits, opts.MaxCommits)
	}

	until := opts.Until.UTC()
	since := opts.Since.UTC()
	if opts.Until.IsZero() && opts.Since.IsZero() {
		until = time.Now().UTC()
		since = until.Add(-time.Duration(DefaultArchMetricsWindowDays) * 24 * time.Hour)
	} else if opts.Until.IsZero() {
		until = since.Add(time.Duration(DefaultArchMetricsWindowDays) * 24 * time.Hour)
	} else if opts.Since.IsZero() {
		since = until.Add(-time.Duration(DefaultArchMetricsWindowDays) * 24 * time.Hour)
	}
	if !since.Before(until) {
		return normalizedGitContractOptions{}, fmt.Errorf("git contract window since (%s) must be before until (%s)", since.Format(time.RFC3339), until.Format(time.RFC3339))
	}
	days := int(math.Round(until.Sub(since).Hours() / 24.0))
	if days < 1 {
		days = 1
	}

	anchorRef := strings.TrimSpace(opts.ShippedAnchorRef)
	if strings.HasPrefix(anchorRef, "-") {
		return normalizedGitContractOptions{}, fmt.Errorf("invalid shipped_anchor_ref %q: leading dash not permitted", anchorRef)
	}

	opsDirRaw := strings.TrimSpace(opts.OpsDir)
	if opsDirRaw == "" {
		opsDirRaw = defaultOpsDir
	}
	opsDir, err := normalizeRepoRelDir(opsDirRaw)
	if err != nil {
		return normalizedGitContractOptions{}, fmt.Errorf("invalid ops_dir %q: %w", opts.OpsDir, err)
	}

	opsPattern := strings.TrimSpace(opts.OpsFilePattern)
	if opsPattern == "" {
		opsPattern = defaultOpsFilePattern
	}
	if _, err := path.Match(opsPattern, "ops.go"); err != nil {
		return normalizedGitContractOptions{}, fmt.Errorf("invalid ops_file_pattern %q: %w", opsPattern, err)
	}

	migsDirRaw := strings.TrimSpace(opts.MigrationsDir)
	if migsDirRaw == "" {
		migsDirRaw = defaultMigrationsDir
	}
	migsDir, err := normalizeRepoRelDir(migsDirRaw)
	if err != nil {
		return normalizedGitContractOptions{}, fmt.Errorf("invalid migrations_dir %q: %w", opts.MigrationsDir, err)
	}

	migReRaw := strings.TrimSpace(opts.MigrationFileRe)
	if migReRaw == "" {
		migReRaw = defaultMigrationFileRe
	}
	migRe, err := regexp.Compile(migReRaw)
	if err != nil {
		return normalizedGitContractOptions{}, fmt.Errorf("invalid migration_file_re %q: %w", migReRaw, err)
	}

	adrDirRaw := strings.TrimSpace(opts.ADRDir)
	if adrDirRaw == "" {
		adrDirRaw = defaultADRDir
	}
	adrDir, err := normalizeRepoRelDir(adrDirRaw)
	if err != nil {
		return normalizedGitContractOptions{}, fmt.Errorf("invalid adr_dir %q: %w", opts.ADRDir, err)
	}

	return normalizedGitContractOptions{
		since: since,
		until: until,
		window: ArchMetricsWindow{
			Start: since,
			End:   until,
			Days:  days,
		},
		maxCommits:       maxCommits,
		shippedAnchorRef: anchorRef,
		opsDir:           opsDir,
		opsFilePattern:   opsPattern,
		migrationsDir:    migsDir,
		migrationFileRe:  migRe,
		adrDir:           adrDir,
	}, nil
}

func resolveGitHead(repoRoot string) (string, bool, error) {
	out, err := runGitReadOnly(repoRoot, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil {
		// Unborn branch / empty repo returns non-zero on HEAD^{commit}.
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return "", false, nil
		}
		return "", false, err
	}
	sha := strings.TrimSpace(string(out))
	if sha == "" {
		return "", false, nil
	}
	return sha, true, nil
}

func resolveShippedAnchor(repoRoot string, cfg normalizedGitContractOptions, headSHA string, hasHead bool) (ref, sha, source string, err error) {
	// Step 1: explicit_ref
	if cfg.shippedAnchorRef != "" {
		out, gitErr := runGitReadOnly(repoRoot, "rev-parse", "--verify", cfg.shippedAnchorRef+"^{commit}")
		if gitErr != nil {
			return "", "", "", fmt.Errorf("invalid shipped_anchor_ref %q: %w", cfg.shippedAnchorRef, gitErr)
		}
		resolved := strings.TrimSpace(string(out))
		if resolved == "" {
			return "", "", "", fmt.Errorf("invalid shipped_anchor_ref %q: empty commit SHA", cfg.shippedAnchorRef)
		}
		return cfg.shippedAnchorRef, resolved, ShippedAnchorSourceExplicitRef, nil
	}

	// Step 4 shortcut for empty repository with no commits.
	if !hasHead {
		return "", "", ShippedAnchorSourceEmptyRepo, nil
	}

	// Step 2: latest_release_tag_before_since (most recent reachable v[0-9]* tag with commit timestamp <= Since).
	tagName, tagSHA, foundTag, err := resolveLatestReleaseTagBeforeSince(repoRoot, headSHA, cfg.since)
	if err != nil {
		return "", "", "", err
	}
	if foundTag {
		return tagName, tagSHA, ShippedAnchorSourceLatestReleaseTagBeforeSince, nil
	}

	// Step 3: window_start_parent (first-parent commit immediately preceding Since,
	// or first parent of oldest in-window commit if present).
	beforeArg := fmt.Sprintf("--before=@%d", cfg.since.Unix())
	out, err := runGitReadOnly(repoRoot, "rev-list", "-n", "1", "--first-parent", beforeArg, headSHA)
	if err != nil {
		return "", "", "", fmt.Errorf("resolve window_start_parent: %w", err)
	}
	if parentSHA := strings.TrimSpace(string(out)); parentSHA != "" {
		return "", parentSHA, ShippedAnchorSourceWindowStartParent, nil
	}

	// Fallback: check if oldest in-window first-parent commit has a parent.
	afterArg := fmt.Sprintf("--after=@%d", cfg.since.Unix()+1)
	untilArg := fmt.Sprintf("--before=@%d", cfg.until.Unix())
	if cfg.since.Unix()+1 <= cfg.until.Unix() {
		winOut, winErr := runGitReadOnly(repoRoot, "rev-list", "--first-parent", "--reverse", afterArg, untilArg, headSHA)
		if winErr == nil {
			lines := splitNonEmptyLines(string(winOut))
			if len(lines) > 0 {
				if pSHA, pErr := resolveFirstParentSHA(repoRoot, lines[0]); pErr == nil && pSHA != "" {
					return "", pSHA, ShippedAnchorSourceWindowStartParent, nil
				}
			}
		}
	}

	// Step 4: empty_repo (no commit precedes Since).
	return "", "", ShippedAnchorSourceEmptyRepo, nil
}

func resolveLatestReleaseTagBeforeSince(repoRoot, headSHA string, since time.Time) (tagName, commitSHA string, found bool, err error) {
	const format = "%(refname:short)%09%(objecttype)%09%(objectname)%09%(committerdate:unix)%09%(*objecttype)%09%(*objectname)%09%(*committerdate:unix)"
	out, err := runGitReadOnly(repoRoot, "for-each-ref", "--merged="+headSHA, "--sort=-v:refname", "--format="+format, "refs/tags/v[0-9]*")
	if err != nil {
		return "", "", false, fmt.Errorf("list release tags: %w", err)
	}

	sinceUnix := since.Unix()
	var bestName, bestSHA string
	var bestUnix int64
	hasBest := false

	for _, line := range splitNonEmptyLines(string(out)) {
		parts := strings.Split(line, "\t")
		if len(parts) < 7 {
			continue
		}
		name := strings.TrimSpace(parts[0])
		if !releaseTagNameRe.MatchString(name) {
			continue
		}

		var objSHA string
		var unixStr string
		switch {
		case parts[1] == "commit":
			objSHA = strings.TrimSpace(parts[2])
			unixStr = strings.TrimSpace(parts[3])
		case parts[1] == "tag" && parts[4] == "commit":
			objSHA = strings.TrimSpace(parts[5])
			unixStr = strings.TrimSpace(parts[6])
		default:
			continue
		}
		if objSHA == "" || unixStr == "" {
			continue
		}
		ts, convErr := strconv.ParseInt(unixStr, 10, 64)
		if convErr != nil {
			continue
		}
		if ts > sinceUnix {
			continue
		}
		// Because for-each-ref is sorted by -v:refname, strictly greater timestamp
		// wins and ties deterministically keep the highest version tag.
		if !hasBest || ts > bestUnix {
			bestName = name
			bestSHA = objSHA
			bestUnix = ts
			hasBest = true
		}
	}
	return bestName, bestSHA, hasBest, nil
}

func listBoundedWindowCommits(repoRoot, headSHA string, since, until time.Time, maxCommits int) ([]gitCommitEntry, bool, error) {
	afterUnix := since.Unix() + 1
	untilUnix := until.Unix()
	if afterUnix > untilUnix {
		return nil, false, nil
	}

	out, err := runGitReadOnly(
		repoRoot,
		"log",
		"--first-parent",
		"--no-merges",
		fmt.Sprintf("--max-count=%d", maxCommits+1),
		"--reverse",
		fmt.Sprintf("--after=@%d", afterUnix),
		fmt.Sprintf("--before=@%d", untilUnix),
		"--format=%H%x09%ct",
		headSHA,
	)
	if err != nil {
		return nil, false, fmt.Errorf("list window commits: %w", err)
	}

	lines := splitNonEmptyLines(string(out))
	commits := make([]gitCommitEntry, 0, len(lines))
	for _, line := range lines {
		parts := strings.SplitN(line, "\t", 2)
		if len(parts) != 2 {
			continue
		}
		sha := strings.TrimSpace(parts[0])
		ts, convErr := strconv.ParseInt(strings.TrimSpace(parts[1]), 10, 64)
		if sha == "" || convErr != nil {
			continue
		}
		committedAt := time.Unix(ts, 0).UTC()
		if !committedAt.After(since) || committedAt.After(until) {
			continue
		}
		commits = append(commits, gitCommitEntry{
			sha:         sha,
			committedAt: committedAt,
		})
	}

	if len(commits) > maxCommits {
		return nil, true, nil
	}
	return commits, false, nil
}

type gitTreeBlob struct {
	objectSHA string
	relPath   string
}

func listGitDirBlobs(repoRoot, ref, relDir string) ([]gitTreeBlob, error) {
	args := []string{"ls-tree", "-z", ref}
	if relDir != "" {
		args = append(args, relDir+"/")
	}
	out, err := runGitReadOnly(repoRoot, args...)
	if err != nil {
		return nil, err
	}

	var blobs []gitTreeBlob
	for _, rec := range bytes.Split(out, []byte{0}) {
		if len(rec) == 0 {
			continue
		}
		tabIdx := bytes.IndexByte(rec, '\t')
		if tabIdx <= 0 || tabIdx >= len(rec)-1 {
			continue
		}
		meta := strings.Fields(string(rec[:tabIdx]))
		if len(meta) < 3 || meta[1] != "blob" {
			continue
		}
		blobs = append(blobs, gitTreeBlob{
			objectSHA: meta[2],
			relPath:   string(rec[tabIdx+1:]),
		})
	}
	sort.Slice(blobs, func(i, j int) bool {
		return blobs[i].relPath < blobs[j].relPath
	})
	return blobs, nil
}

func snapshotGitOpsAtRef(repoRoot, ref, opsDir, opsFilePattern string) (gitOpsTreeSnapshot, error) {
	blobs, err := listGitDirBlobs(repoRoot, ref, opsDir)
	if err != nil {
		return gitOpsTreeSnapshot{}, err
	}

	sigs := make(map[string]OpContractSignature)
	files := make(map[string]string)
	for _, b := range blobs {
		base := path.Base(b.relPath)
		if !matchesOpsFileName(base, opsFilePattern) {
			continue
		}
		src, err := runGitReadOnly(repoRoot, "cat-file", "blob", b.objectSHA)
		if err != nil {
			return gitOpsTreeSnapshot{}, fmt.Errorf("read blob %s (%s): %w", b.relPath, b.objectSHA, err)
		}
		parsedOps, err := parseOpsFromGoSource(b.relPath, src)
		if err != nil {
			return gitOpsTreeSnapshot{}, fmt.Errorf("parse %s at %s: %w", b.relPath, ref, err)
		}
		for _, op := range parsedOps {
			if _, exists := sigs[op.Name]; !exists {
				sigs[op.Name] = op
				files[op.Name] = b.relPath
			}
		}
	}
	return gitOpsTreeSnapshot{sigs: sigs, files: files}, nil
}

func snapshotGitMigrationsAtRef(repoRoot, ref, migrationsDir string, migRe *regexp.Regexp) (map[string]string, error) {
	blobs, err := listGitDirBlobs(repoRoot, ref, migrationsDir)
	if err != nil {
		return nil, err
	}
	out := make(map[string]string)
	for _, b := range blobs {
		base := path.Base(b.relPath)
		if !migRe.MatchString(base) {
			continue
		}
		raw, err := runGitReadOnly(repoRoot, "cat-file", "blob", b.objectSHA)
		if err != nil {
			return nil, fmt.Errorf("read migration blob %s (%s): %w", b.relPath, b.objectSHA, err)
		}
		out[base] = sha256LFHex(raw)
	}
	return out, nil
}

func snapshotGitADRsAtRef(repoRoot, ref, adrDir string) (map[string]string, error) {
	blobs, err := listGitDirBlobs(repoRoot, ref, adrDir)
	if err != nil {
		return nil, err
	}
	out := make(map[string]string)
	for _, b := range blobs {
		base := path.Base(b.relPath)
		m := adrFileNameRe.FindStringSubmatch(base)
		if len(m) != 2 {
			continue
		}
		raw, err := runGitReadOnly(repoRoot, "cat-file", "blob", b.objectSHA)
		if err != nil {
			return nil, fmt.Errorf("read ADR blob %s (%s): %w", b.relPath, b.objectSHA, err)
		}
		out["ADR-"+m[1]] = sha256LFHex(raw)
	}
	return out, nil
}

func listCommitChangedPaths(repoRoot, sha string) ([]string, error) {
	out, err := runGitReadOnly(repoRoot, "diff-tree", "-z", "--no-commit-id", "--name-only", "-r", "--root", sha)
	if err != nil {
		return nil, err
	}
	var paths []string
	for _, rec := range bytes.Split(out, []byte{0}) {
		if len(rec) == 0 {
			continue
		}
		paths = append(paths, string(rec))
	}
	return paths, nil
}

func resolveFirstParentSHA(repoRoot, sha string) (string, error) {
	out, err := runGitReadOnly(repoRoot, "rev-parse", "--verify", sha+"^1")
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return "", nil
		}
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

func runGitReadOnly(repoRoot string, args ...string) ([]byte, error) {
	fullArgs := make([]string, 0, len(args)+2)
	fullArgs = append(fullArgs, "-C", repoRoot)
	fullArgs = append(fullArgs, args...)
	cmd := exec.Command("git", fullArgs...)
	cmd.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0", "LC_ALL=C")
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		errMsg := strings.TrimSpace(stderr.String())
		if errMsg != "" {
			return nil, fmt.Errorf("%w: %s", err, errMsg)
		}
		return nil, err
	}
	return stdout.Bytes(), nil
}

func normalizeRepoRelDir(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "." {
		return "", nil
	}
	slashed := strings.ReplaceAll(trimmed, "\\", "/")
	if strings.HasPrefix(slashed, "/") || filepath.IsAbs(trimmed) {
		return "", fmt.Errorf("path must be relative to repository root")
	}
	cleaned := path.Clean(slashed)
	if cleaned == "." {
		return "", nil
	}
	if cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return "", fmt.Errorf("path traversal outside repository root is not permitted")
	}
	return cleaned, nil
}

func pathMatchesDirectDirFile(relSlashPath, dir string, nameMatch func(string) bool) bool {
	cleaned := path.Clean(strings.ReplaceAll(relSlashPath, "\\", "/"))
	var base string
	if dir == "" {
		if strings.Contains(cleaned, "/") {
			return false
		}
		base = cleaned
	} else {
		prefix := dir + "/"
		if !strings.HasPrefix(cleaned, prefix) {
			return false
		}
		rest := strings.TrimPrefix(cleaned, prefix)
		if strings.Contains(rest, "/") {
			return false
		}
		base = rest
	}
	return nameMatch(base)
}

func matchesOpsFileName(base, opsFilePattern string) bool {
	if !strings.HasSuffix(base, ".go") || strings.HasSuffix(base, "_test.go") {
		return false
	}
	matched, err := path.Match(opsFilePattern, base)
	return err == nil && matched
}

func validateExistingDir(dir, label string) (string, error) {
	trimmed := strings.TrimSpace(dir)
	if trimmed == "" {
		return "", fmt.Errorf("%s must not be empty", label)
	}
	info, err := os.Stat(trimmed)
	if err != nil {
		return "", fmt.Errorf("stat %s %q: %w", label, trimmed, err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("%s %q is not a directory", label, trimmed)
	}
	return trimmed, nil
}

func normalizeLFBytes(b []byte) []byte {
	return bytes.ReplaceAll(b, []byte("\r\n"), []byte("\n"))
}

func sha256LFHex(b []byte) string {
	sum := sha256.Sum256(normalizeLFBytes(b))
	return hex.EncodeToString(sum[:])
}

func splitNonEmptyLines(s string) []string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	raw := strings.Split(s, "\n")
	var out []string
	for _, line := range raw {
		if strings.TrimSpace(line) != "" {
			out = append(out, line)
		}
	}
	return out
}

func opSignatureMapsEqual(a, b map[string]OpContractSignature) bool {
	if len(a) != len(b) {
		return false
	}
	for k, va := range a {
		vb, ok := b[k]
		if !ok || va != vb {
			return false
		}
	}
	return true
}

func stringMapsEqual(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, va := range a {
		vb, ok := b[k]
		if !ok || va != vb {
			return false
		}
	}
	return true
}
