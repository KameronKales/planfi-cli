package factorycontrol

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestCapabilityGraphV1(t *testing.T) {
	corpusDir := filepath.Join("testdata", "capability-graph", "v1")

	// 1. Bidirectional SHA256SUMS verification + UTF-8/no-BOM/LF hygiene across every file.
	sumsRaw, err := os.ReadFile(filepath.Join(corpusDir, "SHA256SUMS"))
	if err != nil {
		t.Fatalf("read SHA256SUMS: %v", err)
	}
	if bytes.HasPrefix(sumsRaw, []byte{0xEF, 0xBB, 0xBF}) {
		t.Fatalf("SHA256SUMS must not contain a UTF-8 BOM")
	}
	if bytes.Contains(sumsRaw, []byte("\r\n")) {
		t.Fatalf("SHA256SUMS must use LF line endings")
	}
	if !utf8.Valid(sumsRaw) {
		t.Fatalf("SHA256SUMS is not valid UTF-8")
	}

	pinned := make(map[string]string)
	for _, line := range strings.Split(strings.TrimSpace(string(sumsRaw)), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) != 2 {
			t.Fatalf("malformed SHA256SUMS line: %q", line)
		}
		if _, dup := pinned[fields[1]]; dup {
			t.Fatalf("duplicate SHA256SUMS entry for %q", fields[1])
		}
		pinned[fields[1]] = fields[0]
	}

	entries, err := os.ReadDir(corpusDir)
	if err != nil {
		t.Fatalf("readdir %s: %v", corpusDir, err)
	}
	seenOnDisk := make(map[string]bool)
	var inputFiles []string
	for _, ent := range entries {
		if ent.IsDir() || ent.Name() == "SHA256SUMS" {
			continue
		}
		seenOnDisk[ent.Name()] = true
		raw, err := os.ReadFile(filepath.Join(corpusDir, ent.Name()))
		if err != nil {
			t.Fatalf("read %s: %v", ent.Name(), err)
		}
		if bytes.HasPrefix(raw, []byte{0xEF, 0xBB, 0xBF}) {
			t.Fatalf("corpus file %s must not contain a UTF-8 BOM", ent.Name())
		}
		if bytes.Contains(raw, []byte("\r\n")) {
			t.Fatalf("corpus file %s must use LF line endings", ent.Name())
		}
		if !utf8.Valid(raw) {
			t.Fatalf("corpus file %s is not valid UTF-8", ent.Name())
		}
		sum := sha256.Sum256(raw)
		gotHex := hex.EncodeToString(sum[:])
		wantHex, ok := pinned[ent.Name()]
		if !ok {
			t.Fatalf("corpus file %s missing from SHA256SUMS", ent.Name())
		}
		if gotHex != wantHex {
			t.Fatalf("SHA256 mismatch for %s: got %s, want %s", ent.Name(), gotHex, wantHex)
		}
		if strings.HasSuffix(ent.Name(), ".input.json") {
			inputFiles = append(inputFiles, ent.Name())
		}
	}
	for name := range pinned {
		if !seenOnDisk[name] {
			t.Fatalf("SHA256SUMS references missing file %s", name)
		}
	}

	requiredPairs := []string{
		"c8-beyond-windows",
		"ac2-partial-root-page-rate-limit",
		"ac2-cold-start-unavailable",
		"ac2-exhaustive-empty-complete",
		"ac3-unmerged-child-and-manual-verify-hold",
		"ac4-multi-parent-parity-pagination",
		"ac5-corrective-reopen-and-idempotent-receipts",
		"forward-compat-unknown-gap-and-status",
	}
	for _, req := range requiredPairs {
		if !seenOnDisk[req+".input.json"] || !seenOnDisk[req+".expected.json"] {
			t.Fatalf("required capability-graph/v1 golden pair missing: %s", req)
		}
	}
	if !seenOnDisk["c8-closure-digest-canonical.json"] {
		t.Fatalf("required canonical RFC 8785 closure-digest fixture missing: c8-closure-digest-canonical.json")
	}
	sort.Strings(inputFiles)

	// 2. Replay every *.input.json / *.expected.json pair and verify determinism,
	//    expected parity, and deterministic Markdown rendering.
	evaluatedByFixture := make(map[string]CapabilityGraphResult, len(inputFiles))
	inputsByFixture := make(map[string]CapabilityGraphCorpusFixtureInput, len(inputFiles))
	for _, inName := range inputFiles {
		fixtureName := strings.TrimSuffix(inName, ".input.json")
		t.Run("corpus/"+fixtureName, func(t *testing.T) {
			inRaw, err := os.ReadFile(filepath.Join(corpusDir, inName))
			if err != nil {
				t.Fatalf("read input: %v", err)
			}
			expRaw, err := os.ReadFile(filepath.Join(corpusDir, fixtureName+".expected.json"))
			if err != nil {
				t.Fatalf("read expected: %v", err)
			}

			var inDoc CapabilityGraphCorpusFixtureInput
			if err := json.Unmarshal(inRaw, &inDoc); err != nil {
				t.Fatalf("unmarshal input: %v", err)
			}
			if inDoc.Schema != CapabilityGraphCorpusSchemaV1 || inDoc.Fixture != fixtureName {
				t.Fatalf("unexpected input header: schema=%q fixture=%q", inDoc.Schema, inDoc.Fixture)
			}

			var expDoc CapabilityGraphCorpusFixtureExpected
			if err := json.Unmarshal(expRaw, &expDoc); err != nil {
				t.Fatalf("unmarshal expected: %v", err)
			}
			if expDoc.Schema != CapabilityGraphCorpusSchemaV1 || expDoc.Fixture != fixtureName {
				t.Fatalf("unexpected expected header: schema=%q fixture=%q", expDoc.Schema, expDoc.Fixture)
			}

			res1, err := EvaluateCapabilityGraph(inDoc.Input)
			if err != nil {
				t.Fatalf("EvaluateCapabilityGraph(%s): %v", fixtureName, err)
			}
			res2, err := EvaluateCapabilityGraph(inDoc.Input)
			if err != nil {
				t.Fatalf("EvaluateCapabilityGraph(%s) repeat: %v", fixtureName, err)
			}
			b1, _ := json.Marshal(res1)
			b2, _ := json.Marshal(res2)
			if !bytes.Equal(b1, b2) {
				t.Fatalf("EvaluateCapabilityGraph(%s) is non-deterministic across repeat runs", fixtureName)
			}

			assertJSONSemanticEqual(t, fixtureName+".result", res1, expDoc.Result)

			// Verify deterministic Markdown rendering.
			md1 := FormatCapabilityGraphMarkdown(res1)
			md2 := FormatCapabilityGraphMarkdown(res1)
			if md1 != md2 || strings.TrimSpace(md1) == "" {
				t.Fatalf("FormatCapabilityGraphMarkdown(%s) is non-deterministic or empty", fixtureName)
			}
			if !strings.Contains(md1, "# Capability Graph Evaluation") || !strings.Contains(md1, "## Capabilities") {
				t.Fatalf("FormatCapabilityGraphMarkdown(%s) missing required headings:\n%s", fixtureName, md1)
			}

			evaluatedByFixture[fixtureName] = res1
			inputsByFixture[fixtureName] = inDoc
		})
	}

	// 3. Legacy-reader negative control on C8 (AC-1).
	t.Run("legacy_reader_negative_control_c8", func(t *testing.T) {
		c8In := inputsByFixture["c8-beyond-windows"]
		c8Res := evaluatedByFixture["c8-beyond-windows"]

		legacy := SimulateLegacyActivityWindow(c8In.Input, c8In.TargetParent)
		if !legacy.LegacyMissedTargetOrEvidence {
			t.Fatalf("legacy negative control must miss aged C8 or its evidence, got %+v", legacy)
		}
		if legacy.LegacyWouldScheduleVerify {
			t.Fatalf("legacy negative control must NOT schedule verify for C8, got %+v", legacy)
		}
		if legacy.ParentVisibleInTop100Mixed || legacy.ParentVisibleInStage290d || legacy.ParentVisibleInManagement120d {
			t.Fatalf("legacy negative control expected C8 evicted from 100-mixed, 90d, and 120d windows, got %+v", legacy)
		}
		if legacy.CommentPage2DeclarationsMissed == 0 {
			t.Fatalf("legacy negative control expected page-2 declaration missed, got 0")
		}

		if len(c8Res.Parents) != 1 {
			t.Fatalf("expected 1 parent in C8 result, got %d", len(c8Res.Parents))
		}
		p := c8Res.Parents[0]
		if p.DeclaredRequiredCount != 10 || p.ProvedMergedCount != 10 || !p.VerifyEligible {
			t.Fatalf("expected C8 10/10 verify_eligible=true, got %d/%d eligible=%t", p.ProvedMergedCount, p.DeclaredRequiredCount, p.VerifyEligible)
		}
		if c8Res.SchedulerStatus != SchedulerStatusWorkAvailable {
			t.Fatalf("expected C8 scheduler_status=%q, got %q", SchedulerStatusWorkAvailable, c8Res.SchedulerStatus)
		}
	})

	// 4. Canonical RFC 8785 closure_digest byte checks and permutation invariance (INV-0005-02).
	t.Run("canonical_closure_digest_rfc8785_bytes", func(t *testing.T) {
		raw, err := os.ReadFile(filepath.Join(corpusDir, "c8-closure-digest-canonical.json"))
		if err != nil {
			t.Fatalf("read c8-closure-digest-canonical.json: %v", err)
		}
		var doc struct {
			Schema              string                        `json:"schema"`
			Fixture             string                        `json:"fixture"`
			Payload             CapabilityGraphClosurePayload `json:"payload"`
			PermutedPayload     CapabilityGraphClosurePayload `json:"permuted_payload"`
			CanonicalJSON       string                        `json:"canonical_json"`
			CanonicalByteLength int                           `json:"canonical_byte_length"`
			ClosureDigest       string                        `json:"closure_digest"`
		}
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatalf("unmarshal canonical closure fixture: %v", err)
		}
		if doc.Schema != CapabilityGraphCorpusSchemaV1 || doc.Fixture != "c8-closure-digest-canonical" {
			t.Fatalf("unexpected canonical fixture header: %q / %q", doc.Schema, doc.Fixture)
		}

		gotDigest, gotBytes, err := ComputeClosureDigestFromPayload(doc.Payload)
		if err != nil {
			t.Fatalf("ComputeClosureDigestFromPayload: %v", err)
		}
		if string(gotBytes) != doc.CanonicalJSON {
			t.Fatalf("canonical RFC 8785 bytes mismatch:\ngot:  %s\nwant: %s", string(gotBytes), doc.CanonicalJSON)
		}
		if len(gotBytes) != doc.CanonicalByteLength {
			t.Fatalf("canonical byte length = %d, want %d", len(gotBytes), doc.CanonicalByteLength)
		}
		directSum := sha256.Sum256([]byte(doc.CanonicalJSON))
		if hex.EncodeToString(directSum[:]) != doc.ClosureDigest || gotDigest != doc.ClosureDigest {
			t.Fatalf("closure_digest mismatch: computed=%s direct=%s pinned=%s", gotDigest, hex.EncodeToString(directSum[:]), doc.ClosureDigest)
		}

		// Permuted slice/prerequisite ordering must emit byte-identical canonical JSON and digest.
		permDigest, permBytes, err := ComputeClosureDigestFromPayload(doc.PermutedPayload)
		if err != nil {
			t.Fatalf("ComputeClosureDigestFromPayload(permuted): %v", err)
		}
		if !bytes.Equal(permBytes, gotBytes) || permDigest != gotDigest {
			t.Fatalf("permuted payload diverged: digest=%s want=%s", permDigest, gotDigest)
		}

		// Must match C8 evaluator output exactly.
		c8Res := evaluatedByFixture["c8-beyond-windows"]
		if c8Res.Parents[0].ClosureDigest != doc.ClosureDigest {
			t.Fatalf("C8 evaluated closure_digest=%s != pinned=%s", c8Res.Parents[0].ClosureDigest, doc.ClosureDigest)
		}
	})

	// 5. Frozen-generation scheduler-vs-4-management-views parity across full client pagination (INV-0005-04).
	t.Run("frozen_generation_scheduler_vs_4_views_full_pagination_parity", func(t *testing.T) {
		fixturesToCheck := []string{
			"c8-beyond-windows",
			"ac2-partial-root-page-rate-limit",
			"ac2-cold-start-unavailable",
			"ac2-exhaustive-empty-complete",
			"ac3-unmerged-child-and-manual-verify-hold",
			"ac4-multi-parent-parity-pagination",
			"ac5-corrective-reopen-and-idempotent-receipts",
		}
		for _, name := range fixturesToCheck {
			t.Run(name, func(t *testing.T) {
				res := evaluatedByFixture[name]
				auth := CapabilityGraphReaderAuth{
					Principal:       "operator@planfi",
					Authenticated:   true,
					AllowedProjects: []string{res.Project},
				}

				// Paginate capabilities with limit=2 (forces multi-page traversal on ac4).
				var allCaps []CapabilityV2Item
				var firstCapEnv ManagementV2Envelope
				cursor := ""
				pages := 0
				for {
					view, err := ProjectCapabilitiesView(res, CapabilityGraphViewQuery{
						Auth:   auth,
						Limit:  2,
						Cursor: cursor,
					})
					if err != nil {
						t.Fatalf("ProjectCapabilitiesView page %d: %v", pages, err)
					}
					if pages == 0 {
						firstCapEnv = view.Envelope
					}
					if view.Envelope.GenerationID != res.Generation.GenerationID {
						t.Fatalf("capabilities page %d generation mismatch: %q vs %q", pages, view.Envelope.GenerationID, res.Generation.GenerationID)
					}
					if view.Envelope.Pagination == nil {
						t.Fatalf("capabilities page %d missing pagination metadata", pages)
					}
					// Client cursor truncation must NEVER signal source coverage truncation.
					if name == "ac4-multi-parent-parity-pagination" && pages == 0 {
						if !view.Envelope.Pagination.HasMore || !view.Envelope.Pagination.ClientTruncated {
							t.Fatalf("expected ac4 page 1 HasMore=true and ClientTruncated=true, got %+v", view.Envelope.Pagination)
						}
						if view.Envelope.Completeness.Status != CapabilityGraphCompletenessComplete || view.Envelope.Completeness.CountsObservedOnly {
							t.Fatalf("client cursor truncation must NOT degrade source completeness: %+v", view.Envelope.Completeness)
						}
					}
					allCaps = append(allCaps, view.Capabilities...)
					pages++
					if !view.Envelope.Pagination.HasMore {
						if view.Envelope.Pagination.NextCursor != "" {
							t.Fatalf("final page must have empty next_cursor")
						}
						break
					}
					cursor = view.Envelope.Pagination.NextCursor
					if cursor == "" {
						t.Fatalf("page with HasMore=true must emit non-empty next_cursor")
					}
				}
				if name == "ac4-multi-parent-parity-pagination" && pages != 2 {
					t.Fatalf("expected 2 pages for 4 capabilities with limit=2, got %d", pages)
				}

				// Paginate roadmap with limit=2.
				var allRoadmap []RoadmapV2Item
				var firstRoadmapEnv ManagementV2Envelope
				cursor = ""
				for {
					view, err := ProjectRoadmapView(res, CapabilityGraphViewQuery{
						Auth:   auth,
						Limit:  2,
						Cursor: cursor,
					})
					if err != nil {
						t.Fatalf("ProjectRoadmapView: %v", err)
					}
					if len(allRoadmap) == 0 && firstRoadmapEnv.GenerationID == "" {
						firstRoadmapEnv = view.Envelope
					}
					allRoadmap = append(allRoadmap, view.Items...)
					if !view.Envelope.Pagination.HasMore {
						break
					}
					cursor = view.Envelope.Pagination.NextCursor
				}

				// Paginate blockers with limit=1.
				var allBlockers []BlockerV2Item
				var firstBlockersEnv ManagementV2Envelope
				cursor = ""
				for {
					view, err := ProjectBlockersView(res, CapabilityGraphViewQuery{
						Auth:   auth,
						Limit:  1,
						Cursor: cursor,
					})
					if err != nil {
						t.Fatalf("ProjectBlockersView: %v", err)
					}
					if firstBlockersEnv.GenerationID == "" {
						firstBlockersEnv = view.Envelope
					}
					allBlockers = append(allBlockers, view.Blockers...)
					if !view.Envelope.Pagination.HasMore {
						break
					}
					cursor = view.Envelope.Pagination.NextCursor
				}

				statusView, err := ProjectStatusView(res, CapabilityGraphViewQuery{Auth: auth})
				if err != nil {
					t.Fatalf("ProjectStatusView: %v", err)
				}

				// Verify identical generation, provenance, completeness, and gaps across all 4 surfaces.
				envelopes := []ManagementV2Envelope{
					firstCapEnv,
					statusView.Envelope,
					firstRoadmapEnv,
					firstBlockersEnv,
				}
				for _, env := range envelopes {
					if env.GenerationID != res.Generation.GenerationID {
						t.Fatalf("surface %s generation_id=%q != %q", env.Surface, env.GenerationID, res.Generation.GenerationID)
					}
					if len(env.Provenance) != 1 {
						t.Fatalf("surface %s expected 1 provenance entry, got %d", env.Surface, len(env.Provenance))
					}
					p := env.Provenance[0]
					if p.Source != CapabilityGraphProvenanceSource ||
						p.ArtifactRef != res.Generation.GenerationID ||
						!p.ObservedAt.Equal(res.Generation.Provenance.ObservedAt) ||
						p.FreshnessSeconds != res.Generation.Provenance.FreshnessSeconds {
						t.Fatalf("surface %s provenance mismatch: got %+v want %+v", env.Surface, p, res.Generation.Provenance)
					}
					if env.Completeness.Status != res.Generation.Completeness.Status {
						t.Fatalf("surface %s completeness.status=%q != %q", env.Surface, env.Completeness.Status, res.Generation.Completeness.Status)
					}
					assertJSONSemanticEqual(t, name+"."+env.Surface+".warnings", env.Completeness.Warnings, statusView.Envelope.Completeness.Warnings)
				}

				// Verify capability IDs, merged counts, dependency blockers, and verification eligibility match scheduler.
				if len(allCaps) != len(res.Parents) || len(allRoadmap) != len(res.Parents) || len(statusView.CapabilityIDs) != len(res.Parents) {
					t.Fatalf("parent count mismatch: sched=%d caps=%d roadmap=%d status=%d",
						len(res.Parents), len(allCaps), len(allRoadmap), len(statusView.CapabilityIDs))
				}
				blockerCaps := make(map[string]bool)
				for _, blk := range allBlockers {
					if blk.CapabilityID != "" {
						blockerCaps[blk.CapabilityID] = true
					}
				}
				for i, sp := range res.Parents {
					wantID := sp.Parent.Normalized().String()
					wantDeps := deriveParentDependencyBlockers(sp)
					cItem := allCaps[i]
					rItem := allRoadmap[i]
					if cItem.CapabilityID != wantID || rItem.CapabilityID != wantID || statusView.CapabilityIDs[i] != wantID {
						t.Fatalf("index %d capability ID mismatch: sched=%s caps=%s roadmap=%s status=%s",
							i, wantID, cItem.CapabilityID, rItem.CapabilityID, statusView.CapabilityIDs[i])
					}
					if cItem.ProvedMergedCount != sp.ProvedMergedCount || rItem.ProvedMergedCount != sp.ProvedMergedCount ||
						statusView.MergedCountsByCapability[wantID].ProvedMergedCount != sp.ProvedMergedCount {
						t.Fatalf("%s proved_merged_count mismatch across views", wantID)
					}
					if cItem.DeclaredRequiredCount != sp.DeclaredRequiredCount || rItem.DeclaredRequiredCount != sp.DeclaredRequiredCount ||
						statusView.MergedCountsByCapability[wantID].DeclaredRequiredCount != sp.DeclaredRequiredCount {
						t.Fatalf("%s declared_required_count mismatch across views", wantID)
					}
					if cItem.VerifyEligible != sp.VerifyEligible || rItem.VerifyEligible != sp.VerifyEligible || rItem.ReadyForVerification != sp.VerifyEligible {
						t.Fatalf("%s verify_eligible mismatch across views", wantID)
					}
					if !reflect.DeepEqual(cItem.DependencyBlockers, wantDeps) || !reflect.DeepEqual(rItem.DependencyBlockers, wantDeps) {
						t.Fatalf("%s dependency_blockers mismatch: caps=%+v roadmap=%+v want=%+v",
							wantID, cItem.DependencyBlockers, rItem.DependencyBlockers, wantDeps)
					}
					statusDeps := statusView.DependencyBlockersByCapability[wantID]
					if len(statusDeps) != len(wantDeps) || (len(wantDeps) > 0 && !reflect.DeepEqual(statusDeps, wantDeps)) {
						t.Fatalf("%s status dependency_blockers mismatch: got=%+v want=%+v", wantID, statusDeps, wantDeps)
					}
					if len(wantDeps) > 0 || len(sp.Gaps) > 0 || strings.TrimSpace(sp.HoldReason) != "" {
						if !blockerCaps[wantID] {
							t.Fatalf("%s expected in blockers view but missing", wantID)
						}
					}
				}
			})
		}

		// Also verify non-empty dependency_blockers parity across all 4 surfaces
		// when a parent depends on an open/unverified prerequisite.
		t.Run("non_empty_dependency_blocker_parity", func(t *testing.T) {
			inCopy := inputsByFixture["ac4-multi-parent-parity-pagination"].Input
			// Mutate #903 in a copy to depend on open #902 instead of closed verified #900.
			rawCopy, _ := json.Marshal(inCopy)
			var mutated CapabilityGraphInput
			_ = json.Unmarshal(rawCopy, &mutated)
			for i := range mutated.Issues {
				if mutated.Issues[i].Repository == "synthetic/planfi-cli" && mutated.Issues[i].Number == 903 {
					mutated.Issues[i].Body = "Parent capability #903.\nDepends-on: #902\n"
					mutated.Issues[i].Capability.DependsOn = []int{902}
				}
			}
			depRes, err := EvaluateCapabilityGraph(mutated)
			if err != nil {
				t.Fatalf("eval mutated dep blocker: %v", err)
			}
			auth := CapabilityGraphReaderAuth{Principal: "operator@planfi", Authenticated: true, AllowedProjects: []string{depRes.Project}}
			bundle, err := ProjectAllManagementViews(depRes, CapabilityGraphViewQuery{Auth: auth})
			if err != nil {
				t.Fatalf("ProjectAllManagementViews: %v", err)
			}
			wantRef := CapabilityGraphRepoIssueRef{Repository: "synthetic/planfi-cli", Number: 902}
			wantID := "synthetic/planfi-cli#903"
			var foundCap, foundRoad, foundBlk bool
			for _, c := range bundle.Capabilities.Capabilities {
				if c.CapabilityID == wantID {
					foundCap = true
					if c.VerifyEligible || !reflect.DeepEqual(c.DependencyBlockers, []CapabilityGraphRepoIssueRef{wantRef}) {
						t.Fatalf("capabilities %s dep blockers=%+v eligible=%t", wantID, c.DependencyBlockers, c.VerifyEligible)
					}
				}
			}
			for _, r := range bundle.Roadmap.Items {
				if r.CapabilityID == wantID {
					foundRoad = true
					if r.VerifyEligible || !reflect.DeepEqual(r.DependencyBlockers, []CapabilityGraphRepoIssueRef{wantRef}) {
						t.Fatalf("roadmap %s dep blockers=%+v eligible=%t", wantID, r.DependencyBlockers, r.VerifyEligible)
					}
				}
			}
			for _, b := range bundle.Blockers.Blockers {
				if b.CapabilityID == wantID && b.Kind == CapabilityGraphBlockerKindDependency && reflect.DeepEqual(b.DependencyBlockers, []CapabilityGraphRepoIssueRef{wantRef}) {
					foundBlk = true
				}
			}
			if !foundCap || !foundRoad || !foundBlk || !reflect.DeepEqual(bundle.Status.DependencyBlockersByCapability[wantID], []CapabilityGraphRepoIssueRef{wantRef}) {
				t.Fatalf("dependency blocker parity failed: cap=%t road=%t blk=%t status=%+v",
					foundCap, foundRoad, foundBlk, bundle.Status.DependencyBlockersByCapability[wantID])
			}
		})

		// Verify filter-scoped parity across all four management v2 surfaces for
		// OnlyVerifyEligible, ParentIssue, and Repository filters (including full
		// pagination and blocker capability_id set agreement).
		t.Run("filtered_query_4_views_parity", func(t *testing.T) {
			ac4Res := evaluatedByFixture["ac4-multi-parent-parity-pagination"]

			// Also build a variant of ac4 where #903 is blocked by open #902 so
			// blocker capability_id sets are exercised both non-empty and empty.
			rawCopy, err := json.Marshal(inputsByFixture["ac4-multi-parent-parity-pagination"].Input)
			if err != nil {
				t.Fatalf("marshal ac4 input: %v", err)
			}
			var blockedInput CapabilityGraphInput
			if err := json.Unmarshal(rawCopy, &blockedInput); err != nil {
				t.Fatalf("unmarshal ac4 input: %v", err)
			}
			for i := range blockedInput.Issues {
				if blockedInput.Issues[i].Repository == "synthetic/planfi-cli" && blockedInput.Issues[i].Number == 903 {
					blockedInput.Issues[i].Body = "Parent capability #903.\nDepends-on: #902\n"
					blockedInput.Issues[i].Capability.DependsOn = []int{902}
				}
			}
			ac4BlockedRes, err := EvaluateCapabilityGraph(blockedInput)
			if err != nil {
				t.Fatalf("eval blocked ac4: %v", err)
			}

			auth := CapabilityGraphReaderAuth{
				Principal:       "operator@planfi",
				Authenticated:   true,
				AllowedProjects: []string{ac4Res.Project},
			}

			cases := []struct {
				name                string
				result              CapabilityGraphResult
				query               CapabilityGraphViewQuery
				wantObservedParents int
				wantDeclared        int
				wantProvedMerged    int
				wantBlockedCapIDs   []string
			}{
				{
					name:                "ac4_only_verify_eligible",
					result:              ac4Res,
					query:               CapabilityGraphViewQuery{Auth: auth, OnlyVerifyEligible: true},
					wantObservedParents: 2,
					wantDeclared:        2,
					wantProvedMerged:    2,
					wantBlockedCapIDs:   []string{},
				},
				{
					name:                "ac4_parent_issue_902",
					result:              ac4Res,
					query:               CapabilityGraphViewQuery{Auth: auth, ParentIssue: 902},
					wantObservedParents: 1,
					wantDeclared:        2,
					wantProvedMerged:    1,
					wantBlockedCapIDs:   []string{},
				},
				{
					name:                "ac4_repository_cli",
					result:              ac4Res,
					query:               CapabilityGraphViewQuery{Auth: auth, Repository: "synthetic/planfi-cli"},
					wantObservedParents: 3,
					wantDeclared:        4,
					wantProvedMerged:    3,
					wantBlockedCapIDs:   []string{},
				},
				{
					name:                "ac4_repository_app",
					result:              ac4Res,
					query:               CapabilityGraphViewQuery{Auth: auth, Repository: "synthetic/planfi-app"},
					wantObservedParents: 1,
					wantDeclared:        1,
					wantProvedMerged:    1,
					wantBlockedCapIDs:   []string{},
				},
				{
					name:                "ac4_blocked_only_verify_eligible",
					result:              ac4BlockedRes,
					query:               CapabilityGraphViewQuery{Auth: auth, OnlyVerifyEligible: true},
					wantObservedParents: 1,
					wantDeclared:        1,
					wantProvedMerged:    1,
					wantBlockedCapIDs:   []string{},
				},
				{
					name:                "ac4_blocked_parent_issue_903",
					result:              ac4BlockedRes,
					query:               CapabilityGraphViewQuery{Auth: auth, ParentIssue: 903},
					wantObservedParents: 1,
					wantDeclared:        1,
					wantProvedMerged:    1,
					wantBlockedCapIDs:   []string{"synthetic/planfi-cli#903"},
				},
				{
					name:                "ac4_blocked_repository_cli",
					result:              ac4BlockedRes,
					query:               CapabilityGraphViewQuery{Auth: auth, Repository: "synthetic/planfi-cli"},
					wantObservedParents: 3,
					wantDeclared:        4,
					wantProvedMerged:    3,
					wantBlockedCapIDs:   []string{"synthetic/planfi-cli#903"},
				},
				{
					name:                "ac4_blocked_repository_app",
					result:              ac4BlockedRes,
					query:               CapabilityGraphViewQuery{Auth: auth, Repository: "synthetic/planfi-app"},
					wantObservedParents: 1,
					wantDeclared:        1,
					wantProvedMerged:    1,
					wantBlockedCapIDs:   []string{},
				},
			}

			for _, tc := range cases {
				t.Run(tc.name, func(t *testing.T) {
					statusView, err := ProjectStatusView(tc.result, tc.query)
					if err != nil {
						t.Fatalf("ProjectStatusView: %v", err)
					}

					// Paginate capabilities with Limit=1 and verify Summary parity on every page.
					var allCaps []CapabilityV2Item
					var capSummary CapabilityCountSummary
					capQuery := tc.query
					capQuery.Limit = 1
					capQuery.Cursor = ""
					for page := 0; ; page++ {
						view, err := ProjectCapabilitiesView(tc.result, capQuery)
						if err != nil {
							t.Fatalf("ProjectCapabilitiesView page %d: %v", page, err)
						}
						if page == 0 {
							capSummary = view.Summary
						} else if view.Summary != capSummary {
							t.Fatalf("capabilities summary drifted across pages: page %d=%+v page 0=%+v", page, view.Summary, capSummary)
						}
						allCaps = append(allCaps, view.Capabilities...)
						if !view.Envelope.Pagination.HasMore {
							break
						}
						capQuery.Cursor = view.Envelope.Pagination.NextCursor
					}

					// Paginate roadmap with Limit=1 and verify Summary parity on every page.
					var allRoadmap []RoadmapV2Item
					var roadmapSummary CapabilityCountSummary
					roadQuery := tc.query
					roadQuery.Limit = 1
					roadQuery.Cursor = ""
					for page := 0; ; page++ {
						view, err := ProjectRoadmapView(tc.result, roadQuery)
						if err != nil {
							t.Fatalf("ProjectRoadmapView page %d: %v", page, err)
						}
						if page == 0 {
							roadmapSummary = view.Summary
						} else if view.Summary != roadmapSummary {
							t.Fatalf("roadmap summary drifted across pages: page %d=%+v page 0=%+v", page, view.Summary, roadmapSummary)
						}
						allRoadmap = append(allRoadmap, view.Items...)
						if !view.Envelope.Pagination.HasMore {
							break
						}
						roadQuery.Cursor = view.Envelope.Pagination.NextCursor
					}

					// Paginate blockers with Limit=1 and verify Summary parity on every page.
					var allBlockers []BlockerV2Item
					var blockersSummary CapabilityCountSummary
					blkQuery := tc.query
					blkQuery.Limit = 1
					blkQuery.Cursor = ""
					for page := 0; ; page++ {
						view, err := ProjectBlockersView(tc.result, blkQuery)
						if err != nil {
							t.Fatalf("ProjectBlockersView page %d: %v", page, err)
						}
						if page == 0 {
							blockersSummary = view.Summary
						} else if view.Summary != blockersSummary {
							t.Fatalf("blockers summary drifted across pages: page %d=%+v page 0=%+v", page, view.Summary, blockersSummary)
						}
						allBlockers = append(allBlockers, view.Blockers...)
						if !view.Envelope.Pagination.HasMore {
							break
						}
						blkQuery.Cursor = view.Envelope.Pagination.NextCursor
					}

					// All four surfaces MUST report identical filter-scoped Summary / Counts.
					if capSummary != statusView.Counts || roadmapSummary != statusView.Counts || blockersSummary != statusView.Counts {
						t.Fatalf("Summary/Counts diverged across 4 views:\n  caps=%+v\n  status=%+v\n  roadmap=%+v\n  blockers=%+v",
							capSummary, statusView.Counts, roadmapSummary, blockersSummary)
					}
					if statusView.Counts.ObservedParents != tc.wantObservedParents ||
						statusView.Counts.TotalDeclaredRequired != tc.wantDeclared ||
						statusView.Counts.TotalProvedMerged != tc.wantProvedMerged {
						t.Fatalf("unexpected filter-scoped counts: got %+v, want observed=%d declared=%d merged=%d",
							statusView.Counts, tc.wantObservedParents, tc.wantDeclared, tc.wantProvedMerged)
					}
					if len(allCaps) != tc.wantObservedParents || len(allRoadmap) != tc.wantObservedParents || len(statusView.CapabilityIDs) != tc.wantObservedParents {
						t.Fatalf("filtered item count mismatch: caps=%d roadmap=%d status=%d want=%d",
							len(allCaps), len(allRoadmap), len(statusView.CapabilityIDs), tc.wantObservedParents)
					}

					// Verify blocker rows' capability_id set matches status.BlockedCapabilityIDs
					// and is a subset of the filtered capability IDs.
					filteredIDSet := make(map[string]bool, len(statusView.CapabilityIDs))
					for i, id := range statusView.CapabilityIDs {
						filteredIDSet[id] = true
						if allCaps[i].CapabilityID != id || allRoadmap[i].CapabilityID != id {
							t.Fatalf("filtered capability ID[%d] mismatch: caps=%s roadmap=%s status=%s",
								i, allCaps[i].CapabilityID, allRoadmap[i].CapabilityID, id)
						}
					}
					blockerCapIDSet := make(map[string]bool)
					for _, blk := range allBlockers {
						if blk.CapabilityID != "" {
							if !filteredIDSet[blk.CapabilityID] {
								t.Fatalf("blocker capability_id %q is outside filtered capability set %v", blk.CapabilityID, statusView.CapabilityIDs)
							}
							blockerCapIDSet[blk.CapabilityID] = true
						}
					}
					gotBlockerCapIDs := sortedMapKeys(blockerCapIDSet)
					if gotBlockerCapIDs == nil {
						gotBlockerCapIDs = []string{}
					}
					gotStatusBlocked := make([]string, len(statusView.BlockedCapabilityIDs))
					copy(gotStatusBlocked, statusView.BlockedCapabilityIDs)
					sort.Strings(gotStatusBlocked)
					if !reflect.DeepEqual(gotBlockerCapIDs, tc.wantBlockedCapIDs) || !reflect.DeepEqual(gotStatusBlocked, tc.wantBlockedCapIDs) {
						t.Fatalf("blocked capability_id set mismatch: blockers=%v status=%v want=%v",
							gotBlockerCapIDs, gotStatusBlocked, tc.wantBlockedCapIDs)
					}
					if statusView.Counts.BlockedParents != len(tc.wantBlockedCapIDs) {
						t.Fatalf("summary BlockedParents=%d, want %d", statusView.Counts.BlockedParents, len(tc.wantBlockedCapIDs))
					}
				})
			}
		})
	})

	// 6. Generation-bound cursor expiry and error checks.
	t.Run("generation_bound_cursor_restart_error", func(t *testing.T) {
		res := evaluatedByFixture["ac4-multi-parent-parity-pagination"]
		auth := CapabilityGraphReaderAuth{
			Principal:       "operator@planfi",
			Authenticated:   true,
			AllowedProjects: []string{res.Project},
		}
		page1, err := ProjectCapabilitiesView(res, CapabilityGraphViewQuery{Auth: auth, Limit: 2})
		if err != nil {
			t.Fatalf("page1: %v", err)
		}
		if page1.Envelope.Pagination == nil || page1.Envelope.Pagination.NextCursor == "" {
			t.Fatalf("expected non-empty next_cursor on page1")
		}

		// Simulate advancing to a new published generation.
		nextGen, err := cloneCapabilityGraphResult(res)
		if err != nil {
			t.Fatalf("clone: %v", err)
		}
		nextGen.Generation.GenerationID = res.Generation.GenerationID + "-next"
		nextGen.Generation.Provenance.ArtifactRef = nextGen.Generation.GenerationID

		_, err = ProjectCapabilitiesView(nextGen, CapabilityGraphViewQuery{
			Auth:   auth,
			Limit:  2,
			Cursor: page1.Envelope.Pagination.NextCursor,
		})
		if !errors.Is(err, ErrExpiredPaginationCursor) {
			t.Fatalf("expected ErrExpiredPaginationCursor, got %v", err)
		}
		var cursorErr *CapabilityGraphCursorError
		if !errors.As(err, &cursorErr) || !cursorErr.RestartRequired || cursorErr.Code != CapabilityGraphCursorErrorCodeGenerationStale {
			t.Fatalf("expected structured restart-pagination cursor error, got %+v", cursorErr)
		}
		if cursorErr.CursorGenerationID != res.Generation.GenerationID || cursorErr.CurrentGenerationID != nextGen.Generation.GenerationID {
			t.Fatalf("unexpected generation IDs in cursor error: %+v", cursorErr)
		}

		// Cross-surface cursor reuse (capabilities cursor passed to roadmap) must fail.
		_, err = ProjectRoadmapView(res, CapabilityGraphViewQuery{
			Auth:   auth,
			Limit:  2,
			Cursor: page1.Envelope.Pagination.NextCursor,
		})
		if !errors.Is(err, ErrInvalidPaginationCursor) {
			t.Fatalf("expected ErrInvalidPaginationCursor on cross-surface cursor, got %v", err)
		}

		// Malformed cursor must fail.
		_, err = ProjectCapabilitiesView(res, CapabilityGraphViewQuery{
			Auth:   auth,
			Limit:  2,
			Cursor: "not-valid-base64!!!",
		})
		if !errors.Is(err, ErrInvalidPaginationCursor) {
			t.Fatalf("expected ErrInvalidPaginationCursor on malformed cursor, got %v", err)
		}
	})

	// 7. Partial, cold-start, empty, and zero-deferred tick disposition distinction (AC-2, AC-4).
	t.Run("partial_cold_start_empty_and_zero_deferred_tick_distinction", func(t *testing.T) {
		partialRes := evaluatedByFixture["ac2-partial-root-page-rate-limit"]
		coldRes := evaluatedByFixture["ac2-cold-start-unavailable"]
		emptyRes := evaluatedByFixture["ac2-exhaustive-empty-complete"]

		auth := CapabilityGraphReaderAuth{
			Principal:       "operator@planfi",
			Authenticated:   true,
			AllowedProjects: []string{"planfi-synthetic"},
		}

		// Partial rate limit: never idle_no_eligible_work, observed-only counts, retry_after surfaced,
		// and a zero-deferred tick is neither a verified empty queue nor an execution failure.
		partialStatus, err := ProjectStatusView(partialRes, CapabilityGraphViewQuery{
			Auth:          auth,
			DeferredCount: 0,
		})
		if err != nil {
			t.Fatalf("partial status: %v", err)
		}
		if partialStatus.SchedulerStatus != SchedulerStatusCapabilityEligibilityUnknown {
			t.Fatalf("partial status=%q, want %q", partialStatus.SchedulerStatus, SchedulerStatusCapabilityEligibilityUnknown)
		}
		if !partialStatus.Envelope.Completeness.CountsObservedOnly || partialStatus.Envelope.Completeness.AllowTotalDisplay {
			t.Fatalf("partial must report observed-only counts and disallow total display: %+v", partialStatus.Envelope.Completeness)
		}
		if partialStatus.Envelope.Completeness.RetryAfter == nil || partialStatus.Envelope.Completeness.RetryAfter.UTC().Format(time.RFC3339) != "2026-12-27T12:15:00Z" {
			t.Fatalf("expected retry_after 2026-12-27T12:15:00Z, got %v", partialStatus.Envelope.Completeness.RetryAfter)
		}
		if partialStatus.TickDisposition.Disposition != SchedulerTickDispositionPartialDiscoveryHold ||
			!partialStatus.TickDisposition.IsPartialDiscovery ||
			partialStatus.TickDisposition.IsVerifiedEmptyQueue ||
			partialStatus.TickDisposition.IsExecutionFailure {
			t.Fatalf("zero-deferred partial tick misclassified: %+v", partialStatus.TickDisposition)
		}

		// Verified exhaustive empty inventory: known zero, complete, verified_empty_queue.
		emptyStatus, err := ProjectStatusView(emptyRes, CapabilityGraphViewQuery{
			Auth:          auth,
			DeferredCount: 0,
		})
		if err != nil {
			t.Fatalf("empty status: %v", err)
		}
		if emptyStatus.SchedulerStatus != SchedulerStatusIdleNoEligibleWork ||
			emptyStatus.Envelope.Completeness.Status != CapabilityGraphCompletenessComplete ||
			emptyStatus.Envelope.Completeness.CountsObservedOnly ||
			!emptyStatus.Envelope.Completeness.AllowTotalDisplay ||
			emptyStatus.Counts.ObservedParents != 0 {
			t.Fatalf("exhaustive empty view mismatch: %+v", emptyStatus)
		}
		if emptyStatus.TickDisposition.Disposition != SchedulerTickDispositionVerifiedEmpty ||
			!emptyStatus.TickDisposition.IsVerifiedEmptyQueue ||
			emptyStatus.TickDisposition.IsPartialDiscovery ||
			emptyStatus.TickDisposition.IsExecutionFailure {
			t.Fatalf("verified empty tick misclassified: %+v", emptyStatus.TickDisposition)
		}

		// Execution failure tick is explicitly distinguished from both.
		execFailStatus, err := ProjectStatusView(partialRes, CapabilityGraphViewQuery{
			Auth:             auth,
			DeferredCount:    0,
			ExecutionFailure: true,
		})
		if err != nil {
			t.Fatalf("exec fail status: %v", err)
		}
		if execFailStatus.TickDisposition.Disposition != SchedulerTickDispositionExecutionFailure ||
			!execFailStatus.TickDisposition.IsExecutionFailure ||
			execFailStatus.TickDisposition.IsVerifiedEmptyQueue ||
			execFailStatus.TickDisposition.IsPartialDiscovery {
			t.Fatalf("execution failure tick misclassified: %+v", execFailStatus.TickDisposition)
		}

		// Cold start: unavailable, counts observed-only, capability_eligibility_unknown.
		coldStatus, err := ProjectStatusView(coldRes, CapabilityGraphViewQuery{Auth: auth})
		if err != nil {
			t.Fatalf("cold status: %v", err)
		}
		if coldStatus.Envelope.Completeness.Status != CapabilityGraphCompletenessUnavailable ||
			coldStatus.SchedulerStatus != SchedulerStatusCapabilityEligibilityUnknown ||
			!coldStatus.Envelope.Completeness.CountsObservedOnly {
			t.Fatalf("cold start view mismatch: %+v", coldStatus)
		}

		// Sanitized recovery instructions redact KnownSecrets.
		secretRes, _ := cloneCapabilityGraphResult(partialRes)
		secretToken := "synthetic-secret-value-998877"
		secretRes.Gaps[0].Message = "rate limit with token " + secretToken
		secretRes.Gaps[0].RecoveryAction = "do not leak " + secretToken
		secretRes.Generation.Completeness.Gaps = secretRes.Gaps
		sanitizedView, err := ProjectStatusView(secretRes, CapabilityGraphViewQuery{
			Auth:         auth,
			KnownSecrets: []string{secretToken},
		})
		if err != nil {
			t.Fatalf("sanitized view: %v", err)
		}
		for _, w := range sanitizedView.Envelope.Completeness.Warnings {
			if strings.Contains(w.Message, secretToken) || strings.Contains(w.RecoveryAction, secretToken) {
				t.Fatalf("raw secret leaked in sanitized warning: %+v", w)
			}
		}
	})

	// 8. Multi-project isolation when two projects share identical issue numbers (#779).
	t.Run("multi_project_isolation_shared_issue_numbers", func(t *testing.T) {
		reg := NewCapabilityGraphProjectRegistry()

		// Project Alpha: alpha/repo#779 (10/10 eligible, complete).
		alphaIn := inputsByFixture["c8-beyond-windows"].Input
		alphaIn.Project = "project-alpha"
		alphaRes, err := EvaluateCapabilityGraph(alphaIn)
		if err != nil {
			t.Fatalf("eval alpha: %v", err)
		}

		// Project Beta: same issue number #779, different project & partial rate limit hold!
		betaIn := inputsByFixture["ac2-partial-root-page-rate-limit"].Input
		betaIn.Project = "project-beta"
		betaRes, err := EvaluateCapabilityGraph(betaIn)
		if err != nil {
			t.Fatalf("eval beta: %v", err)
		}

		if err := reg.PublishProjectGeneration(alphaRes); err != nil {
			t.Fatalf("publish alpha: %v", err)
		}
		if err := reg.PublishProjectGeneration(betaRes); err != nil {
			t.Fatalf("publish beta: %v", err)
		}

		alphaAuth := CapabilityGraphReaderAuth{Principal: "alpha-reader", Authenticated: true, AllowedProjects: []string{"project-alpha"}}
		betaAuth := CapabilityGraphReaderAuth{Principal: "beta-reader", Authenticated: true, AllowedProjects: []string{"project-beta"}}

		alphaBundle, err := reg.ProjectAllViews("project-alpha", CapabilityGraphViewQuery{Auth: alphaAuth})
		if err != nil {
			t.Fatalf("alpha bundle: %v", err)
		}
		betaBundle, err := reg.ProjectAllViews("project-beta", CapabilityGraphViewQuery{Auth: betaAuth})
		if err != nil {
			t.Fatalf("beta bundle: %v", err)
		}

		if alphaBundle.Generation.GenerationID == betaBundle.Generation.GenerationID {
			t.Fatalf("distinct projects must not share generation_id: %q", alphaBundle.Generation.GenerationID)
		}
		if alphaBundle.Capabilities.Capabilities[0].ProvedMergedCount != 10 || !alphaBundle.Capabilities.Capabilities[0].VerifyEligible {
			t.Fatalf("alpha #779 contaminated: %+v", alphaBundle.Capabilities.Capabilities[0])
		}
		if betaBundle.Capabilities.Capabilities[0].ProvedMergedCount != 1 || betaBundle.Capabilities.Capabilities[0].VerifyEligible {
			t.Fatalf("beta #779 contaminated: %+v", betaBundle.Capabilities.Capabilities[0])
		}
		if betaBundle.Status.SchedulerStatus != SchedulerStatusCapabilityEligibilityUnknown {
			t.Fatalf("beta scheduler_status=%q, want capability_eligibility_unknown", betaBundle.Status.SchedulerStatus)
		}

		// Cross-project authorization denied fail-closed.
		if _, err := reg.ProjectCapabilities("project-beta", CapabilityGraphViewQuery{Auth: alphaAuth}); !errors.Is(err, ErrUnauthorizedCapabilityGraphReader) {
			t.Fatalf("alpha reader must be denied beta capabilities, got %v", err)
		}
		if _, err := reg.ProjectStatus("project-alpha", CapabilityGraphViewQuery{Auth: betaAuth}); !errors.Is(err, ErrUnauthorizedCapabilityGraphReader) {
			t.Fatalf("beta reader must be denied alpha status, got %v", err)
		}

		// Cursor minted for Project Alpha must be rejected on Project Beta even for an admin reader.
		adminAuth := CapabilityGraphReaderAuth{Principal: "admin", Authenticated: true, AllowAllProjects: true}
		alphaCursor := encodeCapabilityGraphCursor("project-alpha", CapabilityGraphViewCapabilities, alphaRes.Generation.GenerationID, computeViewFilterHash(CapabilityGraphViewCapabilities, CapabilityGraphViewQuery{}), 1)
		if _, err := reg.ProjectCapabilities("project-beta", CapabilityGraphViewQuery{Auth: adminAuth, Cursor: alphaCursor}); !errors.Is(err, ErrInvalidPaginationCursor) {
			t.Fatalf("project-alpha cursor must fail on project-beta, got %v", err)
		}
	})

	// 9. Unauthorized reader fail-closed denial across all four surfaces.
	t.Run("unauthorized_reader_fail_closed", func(t *testing.T) {
		res := evaluatedByFixture["c8-beyond-windows"]
		deniedAuths := []struct {
			name  string
			query CapabilityGraphViewQuery
		}{
			{
				name:  "unauthenticated",
				query: CapabilityGraphViewQuery{Auth: CapabilityGraphReaderAuth{Principal: "anon", Authenticated: false, AllowAllProjects: true}},
			},
			{
				name:  "empty_principal",
				query: CapabilityGraphViewQuery{Auth: CapabilityGraphReaderAuth{Principal: "  ", Authenticated: true, AllowedProjects: []string{res.Project}}},
			},
			{
				name:  "no_allowed_projects",
				query: CapabilityGraphViewQuery{Auth: CapabilityGraphReaderAuth{Principal: "viewer", Authenticated: true}},
			},
			{
				name:  "wrong_project_scope",
				query: CapabilityGraphViewQuery{Auth: CapabilityGraphReaderAuth{Principal: "viewer", Authenticated: true, AllowedProjects: []string{"other-project"}}},
			},
			{
				name:  "mismatched_query_project",
				query: CapabilityGraphViewQuery{Auth: CapabilityGraphReaderAuth{Principal: "admin", Authenticated: true, AllowAllProjects: true}, Project: "other-project"},
			},
		}
		for _, tc := range deniedAuths {
			t.Run(tc.name, func(t *testing.T) {
				if _, err := ProjectCapabilitiesView(res, tc.query); !errors.Is(err, ErrUnauthorizedCapabilityGraphReader) {
					t.Fatalf("capabilities: expected ErrUnauthorizedCapabilityGraphReader, got %v", err)
				}
				if _, err := ProjectStatusView(res, tc.query); !errors.Is(err, ErrUnauthorizedCapabilityGraphReader) {
					t.Fatalf("status: expected ErrUnauthorizedCapabilityGraphReader, got %v", err)
				}
				if _, err := ProjectRoadmapView(res, tc.query); !errors.Is(err, ErrUnauthorizedCapabilityGraphReader) {
					t.Fatalf("roadmap: expected ErrUnauthorizedCapabilityGraphReader, got %v", err)
				}
				if _, err := ProjectBlockersView(res, tc.query); !errors.Is(err, ErrUnauthorizedCapabilityGraphReader) {
					t.Fatalf("blockers: expected ErrUnauthorizedCapabilityGraphReader, got %v", err)
				}
			})
		}
	})

	// 10. Forward-compatible unknown future gap codes & statuses render indeterminate (never healthy / never idle_no_eligible_work).
	t.Run("forward_compat_unknown_gap_and_status_indeterminate", func(t *testing.T) {
		inRaw, err := os.ReadFile(filepath.Join(corpusDir, "forward-compat-unknown-gap-and-status.input.json"))
		if err != nil {
			t.Fatalf("read forward-compat input: %v", err)
		}
		expRaw, err := os.ReadFile(filepath.Join(corpusDir, "forward-compat-unknown-gap-and-status.expected.json"))
		if err != nil {
			t.Fatalf("read forward-compat expected: %v", err)
		}
		var inDoc struct {
			CapabilityGraphCorpusFixtureInput
			FutureResultProbe CapabilityGraphResult `json:"future_result_probe"`
		}
		if err := json.Unmarshal(inRaw, &inDoc); err != nil {
			t.Fatalf("unmarshal forward-compat input: %v", err)
		}
		var expDoc struct {
			CapabilityGraphCorpusFixtureExpected
			FutureProbeIndeterminate IndeterminateRenderState `json:"future_probe_indeterminate"`
			FutureProbeStatusView    StatusV2View             `json:"future_probe_status_view"`
		}
		if err := json.Unmarshal(expRaw, &expDoc); err != nil {
			t.Fatalf("unmarshal forward-compat expected: %v", err)
		}

		indet := RenderIndeterminateCapabilityGraphState(inDoc.FutureResultProbe)
		assertJSONSemanticEqual(t, "forward-compat.indeterminate", indet, expDoc.FutureProbeIndeterminate)
		if !indet.Indeterminate || indet.Health != ConsumerHealthIndeterminate || indet.AllowNominalIdle || indet.AllowTotalDisplay {
			t.Fatalf("future unknown codes/statuses MUST render indeterminate: %+v", indet)
		}
		if len(indet.UnknownGapCodes) != 1 || indet.UnknownGapCodes[0] != "future_webhook_lag" {
			t.Fatalf("expected unknown gap code future_webhook_lag, got %+v", indet.UnknownGapCodes)
		}
		if indet.UnknownSchedulerStatus != "future_canary_hold" || indet.UnknownCompletenessStatus != "future_degraded" {
			t.Fatalf("expected unknown future statuses recorded, got %+v", indet)
		}

		auth := CapabilityGraphReaderAuth{
			Principal:       "corpus-reader",
			Authenticated:   true,
			AllowedProjects: []string{inDoc.FutureResultProbe.Project},
		}
		bundle, err := ProjectAllManagementViews(inDoc.FutureResultProbe, CapabilityGraphViewQuery{Auth: auth})
		if err != nil {
			t.Fatalf("ProjectAllManagementViews(future): %v", err)
		}
		assertJSONSemanticEqual(t, "forward-compat.status_view", bundle.Status, expDoc.FutureProbeStatusView)
		if !bundle.Status.Envelope.Completeness.Indeterminate || !bundle.Status.Envelope.Completeness.CountsObservedOnly || bundle.Status.Envelope.Completeness.AllowTotalDisplay {
			t.Fatalf("future probe status view must be indeterminate and observed-only: %+v", bundle.Status.Envelope.Completeness)
		}
		if len(bundle.Blockers.Blockers) != 1 || bundle.Blockers.Blockers[0].Kind != CapabilityGraphBlockerKindIndeterminateGap {
			t.Fatalf("future unknown gap must surface as indeterminate_gap blocker: %+v", bundle.Blockers.Blockers)
		}

		// Fail-closed override: even if a producer erroneously wrote idle_no_eligible_work
		// alongside an unrecognized future gap code, DeriveCapabilityGraphSchedulerStatus
		// MUST NOT emit idle_no_eligible_work.
		badIdle, _ := cloneCapabilityGraphResult(inDoc.FutureResultProbe)
		badIdle.Generation.Completeness.Status = CapabilityGraphCompletenessComplete
		badIdle.SchedulerStatus = SchedulerStatusIdleNoEligibleWork
		derivedStatus, derivedCls := DeriveCapabilityGraphSchedulerStatus(badIdle)
		if derivedStatus != SchedulerStatusCapabilityEligibilityUnknown || derivedCls.AllowNominalIdle {
			t.Fatalf("unknown gap code with idle_no_eligible_work must override to capability_eligibility_unknown, got %q (%+v)", derivedStatus, derivedCls)
		}
	})
}
