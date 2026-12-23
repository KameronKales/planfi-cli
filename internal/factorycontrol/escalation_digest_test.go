package factorycontrol

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type digestPrePostFixture struct {
	Schema              string            `json:"schema"`
	Fixture             string            `json:"fixture"`
	Description         string            `json:"description"`
	ContractVersions    map[string]string `json:"contract_versions"`
	DesignatedActorRule struct {
		AllowedAssociations  []string `json:"allowed_author_associations"`
		RejectedAssociations []string `json:"rejected_author_associations"`
	} `json:"designated_actor_policy"`
	BaseIssue   Issue               `json:"base_issue"`
	PreExpected digestPreExpected   `json:"pre_expected"`
	Cases       []digestPrePostCase `json:"cases"`
}

type digestPreExpected struct {
	SpecDigestSHA256 string `json:"spec_digest_sha256"`
	ADRDigestSHA256  string `json:"adr_digest_sha256"`
	Approved         bool   `json:"approved"`
	Status           string `json:"status"`
	NextStage        string `json:"next_stage"`
}

type digestPrePostCase struct {
	Name            string                    `json:"name"`
	Description     string                    `json:"description"`
	Operation       string                    `json:"operation"`
	TargetCommentID int64                     `json:"target_comment_id,omitempty"`
	ReplaceOld      string                    `json:"replace_old,omitempty"`
	ReplaceNew      string                    `json:"replace_new,omitempty"`
	Comments        []Comment                 `json:"comments,omitempty"`
	Expected        digestPrePostCaseExpected `json:"expected"`
}

type digestPrePostCaseExpected struct {
	DigestUnchanged              bool     `json:"digest_unchanged"`
	Approved                     bool     `json:"approved"`
	Status                       string   `json:"status"`
	NextStage                    string   `json:"next_stage"`
	ExpectedErrorCodes           []string `json:"expected_error_codes,omitempty"`
	DesignatedActor              []bool   `json:"designated_actor,omitempty"`
	StandaloneEnvelopeRecognized []bool   `json:"standalone_envelope_recognized,omitempty"`
}

func cloneIssueForDigestTest(iss Issue) Issue {
	cp := iss
	cp.Labels = append([]string(nil), iss.Labels...)
	cp.Comments = append([]Comment(nil), iss.Comments...)
	return cp
}

func validProvenanceEnvelopeBody(issue int, pr *int, headSHA string) string {
	epoch := 0
	rec := EscalationProvenance{
		Schema:             FactoryEscalationSchemaV1,
		Repository:         "sample/factory",
		Issue:              issue,
		PR:                 pr,
		HeadSHA:            headSHA,
		Epoch:              &epoch,
		PolicyVersion:      DefaultEscalationPolicyVersion,
		FailureClass:       FailureClassImplementationDefect,
		RoutingAction:      EscalationActionCorrectiveRetry,
		ReasonCode:         "verified_review_rejection",
		ActionKey:          BuildEscalationActionKey("sample/factory", issue, pr, epoch, 1, headSHA, EscalationActionCorrectiveRetry),
		ReviewIDs:          []int64{91},
		CIAttempts:         []CIAttemptEvidence{},
		ActionableFindings: []string{"Fix deterministic ordering"},
		ReviewWaived:       false,
	}
	if pr == nil {
		rec.FailureClass = FailureClassProductOrFinancialAmbiguity
		rec.RoutingAction = EscalationActionEscalateNeedsHuman
		rec.ReasonCode = "missing_spendable_asset_election"
		rec.ActionKey = BuildEscalationActionKey("sample/factory", issue, nil, epoch, 1, "", EscalationActionEscalateNeedsHuman)
		rec.ReviewIDs = []int64{}
	}
	raw, err := json.Marshal(rec)
	if err != nil {
		panic(err)
	}
	return "<!-- planfi-escalation-provenance: " + string(raw) + " -->"
}

func validAdjudicationEnvelopeBody(issue, pr int, headSHA string) string {
	epoch := 0
	rec := EscalationAdjudicationRecord{
		Schema:         FactoryAdjudicationSchemaV1,
		Repository:     "sample/factory",
		Issue:          issue,
		PR:             pr,
		HeadSHA:        headSHA,
		Epoch:          &epoch,
		PolicyVersion:  DefaultEscalationPolicyVersion,
		AssignmentID:   "adj-2053-2060-e0",
		EvidenceDigest: "dc7692d420108a699190084abde3e2a03f4086c9e3eb1034aca720b48d81e040",
		Verdict:        AdjudicationVerdictRemediate,
		Rationale:      "Scope fix to deterministic comment filter and rerun unit tests.",
	}
	raw, err := json.Marshal(rec)
	if err != nil {
		panic(err)
	}
	return "<!-- planfi-adjudication: " + string(raw) + " -->"
}

func TestEscalationSpecDigest(t *testing.T) {
	const (
		issueNum = 2053
		prNum    = 2060
		fullHead = "1111111111111111111111111111111111111111"
	)

	t.Run("non_spec_regex_not_widened", func(t *testing.T) {
		prov := validProvenanceEnvelopeBody(issueNum, intPtr(prNum), fullHead)
		adj := validAdjudicationEnvelopeBody(issueNum, prNum, fullHead)

		if nonSpecCommentRe.MatchString(prov) {
			t.Fatalf("nonSpecCommentRe must NOT match planfi-escalation-provenance")
		}
		if nonSpecCommentRe.MatchString(adj) {
			t.Fatalf("nonSpecCommentRe must NOT match planfi-adjudication")
		}
		if controlMarkerStripRe.MatchString(prov) {
			t.Fatalf("controlMarkerStripRe must NOT strip planfi-escalation-provenance")
		}
		if controlMarkerStripRe.MatchString(adj) {
			t.Fatalf("controlMarkerStripRe must NOT strip planfi-adjudication")
		}
	})

	t.Run("designated_actor_policy", func(t *testing.T) {
		cases := []struct {
			assoc string
			want  bool
		}{
			{assoc: "OWNER", want: true},
			{assoc: "owner", want: true},
			{assoc: " MEMBER ", want: true},
			{assoc: "COLLABORATOR", want: true},
			{assoc: "", want: false},
			{assoc: "   ", want: false},
			{assoc: "NONE", want: false},
			{assoc: "CONTRIBUTOR", want: false},
			{assoc: "FIRST_TIME_CONTRIBUTOR", want: false},
			{assoc: "FIRST_TIMER", want: false},
			{assoc: "MANNEQUIN", want: false},
			{assoc: "BOT", want: false},
		}
		provBody := validProvenanceEnvelopeBody(issueNum, intPtr(prNum), fullHead)
		adjBody := validAdjudicationEnvelopeBody(issueNum, prNum, fullHead)

		for _, tc := range cases {
			cProv := Comment{ID: 1, Author: "actor", AuthorAssociation: tc.assoc, Body: provBody}
			if got := IsDesignatedControlEnvelopeActor(cProv); got != tc.want {
				t.Errorf("IsDesignatedControlEnvelopeActor(assoc=%q) = %v, want %v", tc.assoc, got, tc.want)
			}
			if got := IsStandaloneControlEnvelopeComment(issueNum, cProv); got != tc.want {
				t.Errorf("IsStandaloneControlEnvelopeComment(provenance, assoc=%q) = %v, want %v", tc.assoc, got, tc.want)
			}
			cAdj := Comment{ID: 2, Author: "actor", AuthorAssociation: tc.assoc, Body: adjBody}
			if got := IsStandaloneControlEnvelopeComment(issueNum, cAdj); got != tc.want {
				t.Errorf("IsStandaloneControlEnvelopeComment(adjudication, assoc=%q) = %v, want %v", tc.assoc, got, tc.want)
			}
		}
	})

	t.Run("standalone_parser_edge_cases", func(t *testing.T) {
		validProv := validProvenanceEnvelopeBody(issueNum, intPtr(prNum), fullHead)
		validPRLessProv := validProvenanceEnvelopeBody(issueNum, nil, "")
		validAdj := validAdjudicationEnvelopeBody(issueNum, prNum, fullHead)

		acceptBodies := []struct {
			name string
			body string
		}{
			{name: "valid_pr_bound_provenance", body: validProv},
			{name: "valid_pr_less_provenance", body: validPRLessProv},
			{name: "valid_adjudication", body: validAdj},
			{name: "valid_with_crlf_and_padding", body: "\r\n  " + validProv + "  \r\n"},
			{name: "valid_adjudication_with_crlf_and_padding", body: "\r\n\t" + validAdj + "\t\r\n"},
		}
		for _, tc := range acceptBodies {
			c := Comment{ID: 10, Author: "factory-bot", AuthorAssociation: "OWNER", Body: tc.body}
			if !IsStandaloneControlEnvelopeComment(issueNum, c) {
				t.Errorf("expected %s to be accepted as standalone control envelope", tc.name)
			}
			// Issue number <= 0 must always fail closed.
			if IsStandaloneControlEnvelopeComment(0, c) {
				t.Errorf("expected issueNumber=0 to fail closed for %s", tc.name)
			}
			// Wrong issue number must always fail closed.
			if IsStandaloneControlEnvelopeComment(issueNum+1, c) {
				t.Errorf("expected mismatched issueNumber to fail closed for %s", tc.name)
			}
		}

		// Direct ParseEscalationProvenanceEnvelope positive & negative checks.
		parsedProv, err := ParseEscalationProvenanceEnvelope("\r\n " + validProv + " \r\n")
		if err != nil {
			t.Fatalf("ParseEscalationProvenanceEnvelope(valid) unexpected error: %v", err)
		}
		if parsedProv.Issue != issueNum || parsedProv.Schema != FactoryEscalationSchemaV1 || parsedProv.ReviewWaived {
			t.Fatalf("ParseEscalationProvenanceEnvelope(valid) unexpected record: %+v", parsedProv)
		}
		if _, err := ParseEscalationProvenanceEnvelope("prose\n" + validProv); err == nil {
			t.Fatalf("ParseEscalationProvenanceEnvelope(mixed prose) expected error, got nil")
		}

		rejectBodies := []struct {
			name string
			body string
		}{
			{name: "empty", body: ""},
			{name: "whitespace", body: "   \r\n  "},
			{name: "degenerate_html_comment_5", body: "<!-->"},
			{name: "degenerate_html_comment_6", body: "<!--->"},
			{name: "empty_html_comment", body: "<!---->"},
			{name: "fenced_provenance", body: "```html\n" + validProv + "\n```"},
			{name: "fenced_adjudication", body: "```html\n" + validAdj + "\n```"},
			{name: "quoted_provenance", body: "> " + validProv},
			{name: "leading_prose", body: "Review note\n" + validProv},
			{name: "trailing_prose", body: validAdj + "\nExtra note"},
			{name: "two_comments", body: validProv + "\n" + validAdj},
			{name: "sandwiched_prose_between_comments", body: validProv + "\nEdit AC-1\n<!-- note -->"},
			{name: "leading_junk_inside_comment", body: "<!-- note: planfi-escalation-provenance: {} -->"},
			{name: "trailing_junk_inside_comment", body: strings.TrimSuffix(validProv, "-->") + " extra -->"},
			{name: "trailing_json_object_inside_comment", body: strings.TrimSuffix(validProv, "-->") + " {} -->"},
			{name: "malformed_json", body: `<!-- planfi-escalation-provenance: {"schema":"factory-escalation/v1", -->`},
			{name: "non_object_json_array", body: `<!-- planfi-escalation-provenance: [] -->`},
			{name: "marker_schema_swap_prov_with_adj", body: strings.Replace(validAdj, "planfi-adjudication", "planfi-escalation-provenance", 1)},
			{name: "marker_schema_swap_adj_with_prov", body: strings.Replace(validProv, "planfi-escalation-provenance", "planfi-adjudication", 1)},
			{name: "wrong_schema_version", body: strings.Replace(validProv, `"factory-escalation/v1"`, `"factory-escalation/v2"`, 1)},
			{name: "provenance_review_waived_true", body: strings.Replace(validProv, `"review_waived":false`, `"review_waived":true`, 1)},
			{name: "provenance_short_head_sha", body: strings.Replace(validProv, fullHead, "1111111", 1)},
			{name: "provenance_null_epoch", body: strings.Replace(validProv, `"epoch":0`, `"epoch":null`, 1)},
			{name: "provenance_missing_action_key", body: strings.Replace(validProv, `"action_key":`, `"ignored_key":`, 1)},
			{name: "provenance_corrective_retry_empty_evidence", body: strings.Replace(validProv, `"review_ids":[91]`, `"review_ids":[]`, 1)},
			{name: "provenance_pr_less_with_nonempty_head", body: strings.Replace(validPRLessProv, `"head_sha":""`, `"head_sha":"`+fullHead+`"`, 1)},
			{name: "adjudication_non_sha256_evidence_digest", body: strings.Replace(validAdj, "dc7692d420108a699190084abde3e2a03f4086c9e3eb1034aca720b48d81e040", "not-a-sha256", 1)},
			{name: "adjudication_invalid_verdict", body: strings.Replace(validAdj, `"REMEDIATE"`, `"APPROVE"`, 1)},
			{name: "adjudication_missing_assignment_id", body: strings.Replace(validAdj, `"assignment_id":`, `"ignored_assignment":`, 1)},
			{name: "adjudication_null_epoch", body: strings.Replace(validAdj, `"epoch":0`, `"epoch":null`, 1)},
			{name: "adjudication_short_head_sha", body: strings.Replace(validAdj, fullHead, "1111111", 1)},
		}
		for _, tc := range rejectBodies {
			c := Comment{ID: 20, Author: "factory-bot", AuthorAssociation: "OWNER", Body: tc.body}
			if IsStandaloneControlEnvelopeComment(issueNum, c) {
				t.Errorf("expected %s to be REJECTED as standalone control envelope", tc.name)
			}
		}
	})

	t.Run("standalone_envelope_does_not_trigger_arch_gate_heuristics", func(t *testing.T) {
		now := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
		routine := Issue{
			Number: 2054,
			Title:  "Fix typo in CLI flag help text",
			Body:   "Update one help sentence.",
			Labels: []string{"stage:ready", "mix:dx"},
		}
		preCls := ClassifyArchitectureGate(routine, ArchGateContext{})
		if preCls.Required {
			t.Fatalf("expected routine issue to be exempt before control envelope, got %+v", preCls)
		}

		epoch := 0
		prov := EscalationProvenance{
			Schema:             FactoryEscalationSchemaV1,
			Repository:         "sample/factory",
			Issue:              2054,
			PR:                 intPtr(2061),
			HeadSHA:            fullHead,
			Epoch:              &epoch,
			PolicyVersion:      DefaultEscalationPolicyVersion,
			FailureClass:       FailureClassImplementationDefect,
			RoutingAction:      EscalationActionCorrectiveRetry,
			ReasonCode:         "verified_review_rejection",
			ActionKey:          BuildEscalationActionKey("sample/factory", 2054, intPtr(2061), epoch, 1, fullHead, EscalationActionCorrectiveRetry),
			ReviewIDs:          []int64{99},
			CIAttempts:         []CIAttemptEvidence{},
			ActionableFindings: []string{"pr-reviewer-gate flagged storage migration text mention in review log"},
			ReviewWaived:       false,
		}
		rawProv, err := json.Marshal(prov)
		if err != nil {
			t.Fatal(err)
		}
		post := cloneIssueForDigestTest(routine)
		post.Comments = append(post.Comments, Comment{
			ID:                301,
			Author:            "factory-controller",
			AuthorAssociation: "OWNER",
			CreatedAt:         now,
			Body:              "<!-- planfi-escalation-provenance: " + string(rawProv) + " -->",
		})
		postCls := ClassifyArchitectureGate(post, ArchGateContext{})
		if postCls.Required {
			t.Fatalf("standalone control envelope must not trigger arch gate heuristics, got %+v", postCls)
		}
		if ComputeSpecDigest(post) != ComputeSpecDigest(routine) {
			t.Fatalf("standalone control envelope mutated routine issue spec digest")
		}
	})

	t.Run("pre_post_prd_fixture", func(t *testing.T) {
		fixturePath := filepath.Join("testdata", "escalation", "v1", "digest-pre-post.json")
		raw, err := os.ReadFile(fixturePath)
		if err != nil {
			t.Fatalf("read fixture %s: %v", fixturePath, err)
		}
		if bytes.HasPrefix(raw, []byte{0xEF, 0xBB, 0xBF}) {
			t.Fatalf("fixture %s must not contain a UTF-8 BOM", fixturePath)
		}
		if bytes.Contains(raw, []byte("\r\n")) {
			t.Fatalf("fixture %s must use LF line endings", fixturePath)
		}

		var fx digestPrePostFixture
		if err := json.Unmarshal(raw, &fx); err != nil {
			t.Fatalf("unmarshal fixture %s: %v", fixturePath, err)
		}
		if fx.Schema != EscalationGoldenCorpusSchemaV1 {
			t.Fatalf("fixture schema = %q, want %q", fx.Schema, EscalationGoldenCorpusSchemaV1)
		}
		if fx.Fixture != "digest-pre-post" {
			t.Fatalf("fixture name = %q, want %q", fx.Fixture, "digest-pre-post")
		}

		// Verify designated-actor policy documented in fixture matches code policy.
		for _, assoc := range fx.DesignatedActorRule.AllowedAssociations {
			if !IsDesignatedControlEnvelopeActor(Comment{AuthorAssociation: assoc}) {
				t.Errorf("fixture allowed association %q was rejected by IsDesignatedControlEnvelopeActor", assoc)
			}
		}
		for _, assoc := range fx.DesignatedActorRule.RejectedAssociations {
			if IsDesignatedControlEnvelopeActor(Comment{AuthorAssociation: assoc}) {
				t.Errorf("fixture rejected association %q was accepted by IsDesignatedControlEnvelopeActor", assoc)
			}
		}

		// Verify pre-state digest and approval match pinned fixture expectations.
		preDigest := ComputeSpecDigest(fx.BaseIssue)
		if preDigest != fx.PreExpected.SpecDigestSHA256 {
			t.Fatalf("pre spec digest = %s, want %s", preDigest, fx.PreExpected.SpecDigestSHA256)
		}
		preRes := ValidateArchApproval(fx.BaseIssue, ArchApprovalOptions{
			SpecAuthorIdentity: "anthropic/claude-opus-4",
		})
		if preRes.CurrentSpecDigestSHA256 != fx.PreExpected.SpecDigestSHA256 {
			t.Fatalf("preRes.CurrentSpecDigestSHA256 = %s, want %s", preRes.CurrentSpecDigestSHA256, fx.PreExpected.SpecDigestSHA256)
		}
		if preRes.CurrentADRDigestSHA256 != fx.PreExpected.ADRDigestSHA256 {
			t.Fatalf("preRes.CurrentADRDigestSHA256 = %s, want %s", preRes.CurrentADRDigestSHA256, fx.PreExpected.ADRDigestSHA256)
		}
		if preRes.Approved != fx.PreExpected.Approved || preRes.Status != fx.PreExpected.Status || preRes.NextStage != fx.PreExpected.NextStage {
			t.Fatalf("pre approval = (approved=%v status=%q next=%q errors=%+v), want (approved=%v status=%q next=%q)",
				preRes.Approved, preRes.Status, preRes.NextStage, preRes.Errors,
				fx.PreExpected.Approved, fx.PreExpected.Status, fx.PreExpected.NextStage)
		}

		// Execute every pre/post case in the portable fixture.
		for _, tc := range fx.Cases {
			t.Run(tc.Name, func(t *testing.T) {
				iss := cloneIssueForDigestTest(fx.BaseIssue)
				switch tc.Operation {
				case "append_comments":
					if len(tc.Expected.DesignatedActor) != len(tc.Comments) {
						t.Fatalf("fixture case %s: designated_actor count %d != comments count %d", tc.Name, len(tc.Expected.DesignatedActor), len(tc.Comments))
					}
					if len(tc.Expected.StandaloneEnvelopeRecognized) != len(tc.Comments) {
						t.Fatalf("fixture case %s: standalone_envelope_recognized count %d != comments count %d", tc.Name, len(tc.Expected.StandaloneEnvelopeRecognized), len(tc.Comments))
					}
					for i, c := range tc.Comments {
						if got := IsDesignatedControlEnvelopeActor(c); got != tc.Expected.DesignatedActor[i] {
							t.Errorf("comment[%d] IsDesignatedControlEnvelopeActor = %v, want %v", i, got, tc.Expected.DesignatedActor[i])
						}
						if got := IsStandaloneControlEnvelopeComment(iss.Number, c); got != tc.Expected.StandaloneEnvelopeRecognized[i] {
							t.Errorf("comment[%d] IsStandaloneControlEnvelopeComment = %v, want %v", i, got, tc.Expected.StandaloneEnvelopeRecognized[i])
						}
					}
					iss.Comments = append(iss.Comments, tc.Comments...)
				case "edit_prd_comment":
					replaced := false
					for i := range iss.Comments {
						if iss.Comments[i].ID == tc.TargetCommentID {
							if !strings.Contains(iss.Comments[i].Body, tc.ReplaceOld) {
								t.Fatalf("target comment %d missing substring %q", tc.TargetCommentID, tc.ReplaceOld)
							}
							iss.Comments[i].Body = strings.Replace(iss.Comments[i].Body, tc.ReplaceOld, tc.ReplaceNew, 1)
							replaced = true
							break
						}
					}
					if !replaced {
						t.Fatalf("target comment %d not found in base_issue", tc.TargetCommentID)
					}
				case "edit_issue_body":
					if !strings.Contains(iss.Body, tc.ReplaceOld) {
						t.Fatalf("base_issue body missing substring %q", tc.ReplaceOld)
					}
					iss.Body = strings.Replace(iss.Body, tc.ReplaceOld, tc.ReplaceNew, 1)
				default:
					t.Fatalf("unsupported fixture operation %q", tc.Operation)
				}

				postDigest := ComputeSpecDigest(iss)
				digestUnchanged := postDigest == preDigest
				if digestUnchanged != tc.Expected.DigestUnchanged {
					t.Fatalf("digest_unchanged = %v (pre=%s post=%s), want %v", digestUnchanged, preDigest, postDigest, tc.Expected.DigestUnchanged)
				}

				postRes := ValidateArchApproval(iss, ArchApprovalOptions{
					SpecAuthorIdentity: "anthropic/claude-opus-4",
				})
				if postRes.Approved != tc.Expected.Approved || postRes.Status != tc.Expected.Status || postRes.NextStage != tc.Expected.NextStage {
					t.Fatalf("post approval = (approved=%v status=%q next=%q errors=%+v), want (approved=%v status=%q next=%q)",
						postRes.Approved, postRes.Status, postRes.NextStage, postRes.Errors,
						tc.Expected.Approved, tc.Expected.Status, tc.Expected.NextStage)
				}
				for _, wantCode := range tc.Expected.ExpectedErrorCodes {
					if !hasArchErrorCode(postRes, wantCode) {
						t.Errorf("expected error code %q in %+v", wantCode, postRes.Errors)
					}
				}
			})
		}

		// Also verify cumulative scenario: appending valid standalone envelopes first
		// and THEN editing the PRD still changes the digest and invalidates approval.
		t.Run("append_valid_envelopes_then_edit_prd_invalidates_approval", func(t *testing.T) {
			iss := cloneIssueForDigestTest(fx.BaseIssue)
			iss.Comments = append(iss.Comments, fx.Cases[0].Comments...)
			if got := ComputeSpecDigest(iss); got != preDigest {
				t.Fatalf("valid standalone envelopes mutated digest before edit: got %s want %s", got, preDigest)
			}
			// Edit AC-8 text inside the PRD comment.
			iss.Comments[0].Body = strings.Replace(
				iss.Comments[0].Body,
				"Keep the PRD inside its digest.",
				"Keep the PRD and all fenced examples inside its digest.",
				1,
			)
			if got := ComputeSpecDigest(iss); got == preDigest {
				t.Fatalf("editing PRD after appending valid standalone envelopes must change spec digest")
			}
			res := ValidateArchApproval(iss, ArchApprovalOptions{
				SpecAuthorIdentity: "anthropic/claude-opus-4",
			})
			if res.Approved || res.Status != "stale" || !hasArchErrorCode(res, "stale_spec_digest") {
				t.Fatalf("expected stale_spec_digest after PRD edit, got %+v", res)
			}
		})
	})
}
