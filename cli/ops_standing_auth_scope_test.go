package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/planning"
)

type standingAuthCLIEnvelope struct {
	APIVersion int             `json:"apiVersion"`
	OK         bool            `json:"ok"`
	Result     json.RawMessage `json:"result"`
	Error      *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
		Pointer string `json:"pointer"`
	} `json:"error"`
}

func runStandingAuthCLIJSON(t *testing.T, args []string, stdin string) (standingAuthCLIEnvelope, error) {
	t.Helper()
	var out bytes.Buffer
	err := Run(context.Background(), args, strings.NewReader(stdin), &out)
	var env standingAuthCLIEnvelope
	if decErr := json.Unmarshal(out.Bytes(), &env); decErr != nil {
		t.Fatalf("decode JSON envelope for %v: %v\nraw: %s", args, decErr, out.String())
	}
	return env, err
}

func seedStandingAuthCLITestHousehold(t *testing.T) (string, string) {
	t.Helper()
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "standing-auth-cli.sqlite")

	if _, err := withHousehold(ctx, dbPath, func(h *planning.Household) (any, error) {
		if _, err := h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
			EffectiveAt: "2026-01-01",
			Payload: planning.HouseholdEntity{
				ID:          "entity-alex",
				Kind:        "person",
				DisplayName: "Alex Rivera",
			},
		}); err != nil {
			return nil, err
		}
		return h.SaveStandingAuthorization(ctx, planning.SaveStandingAuthorizationRequest{
			EffectiveAt: "2026-04-01",
			Payload: planning.StandingAuthorization{
				ID:               "grant-cli-q2",
				Title:            "CLI Q2 Routine Proposals",
				AuthorizedActors: []string{"agent:bookkeeper"},
				Limits: map[planning.StandingAuthorizationClass]planning.StandingAuthorizationClassLimit{
					planning.StandingAuthClassRoutineProposalCommit: {},
					planning.StandingAuthClassMonthlyClose:          {},
				},
				RequiredEvidence:  planning.StandingAuthorizationEvidence{},
				CumulativePeriod:  planning.StandingAuthPeriodMonthly,
				EffectiveFrom:     "2026-04-01",
				ExpiresAt:         "2026-06-30",
				ProhibitedActions: planning.StandingAuthPermanentProhibitedActions(),
				ApprovedBy:        []string{"entity-alex"},
			},
		})
	}); err != nil {
		t.Fatalf("seedStandingAuthCLITestHousehold: %v", err)
	}
	return dbPath, "grant-cli-q2"
}

func TestStandingAuthCLIFlagValidationAndScoping(t *testing.T) {
	dbPath, grantID := seedStandingAuthCLITestHousehold(t)

	// 1. Flag pairing & format rejections (fail closed).
	badFlagCases := []struct {
		name     string
		args     []string
		wantCode string
		wantMsg  string
	}{
		{
			name:     "actor without as-of",
			args:     []string{"--json", "--db", dbPath, "--standing-auth-actor", "agent:bookkeeper", "ops", "household-state"},
			wantCode: "invalid_input",
			wantMsg:  "--standing-auth-as-of",
		},
		{
			name:     "as-of without actor",
			args:     []string{"--json", "--db", dbPath, "--standing-auth-as-of", "2026-06-05", "ops", "household-state"},
			wantCode: "invalid_input",
			wantMsg:  "--standing-auth-actor",
		},
		{
			name:     "invalid as-of format",
			args:     []string{"--json", "--db", dbPath, "--standing-auth-actor", "agent:bookkeeper", "--standing-auth-as-of", "not-a-date", "ops", "household-state"},
			wantCode: "invalid_input",
			wantMsg:  "--standing-auth-as-of",
		},
		{
			name:     "invalid actor with whitespace",
			args:     []string{"--json", "--db", dbPath, "--standing-auth-actor", "agent bad", "--standing-auth-as-of", "2026-06-05", "ops", "household-state"},
			wantCode: "invalid_input",
			wantMsg:  "--standing-auth-actor",
		},
		{
			name:     "duplicate actor flag",
			args:     []string{"--json", "--db", dbPath, "--standing-auth-actor", "agent:a", "--standing-auth-actor", "agent:b", "--standing-auth-as-of", "2026-06-05", "ops", "household-state"},
			wantCode: "invalid_input",
			wantMsg:  "cannot be repeated",
		},
		{
			name:     "non-ops command rejected",
			args:     []string{"--json", "--db", dbPath, "--standing-auth-actor", "agent:bookkeeper", "--standing-auth-as-of", "2026-06-05", "version"},
			wantCode: "write_not_permitted",
			wantMsg:  "only supported with planfi ops",
		},
	}
	for _, tc := range badFlagCases {
		env, err := runStandingAuthCLIJSON(t, tc.args, `{}`)
		if err == nil || env.OK || env.Error == nil || env.Error.Code != tc.wantCode || !strings.Contains(env.Error.Message, tc.wantMsg) {
			t.Fatalf("%s: got err=%v env=%+v, want code=%s msg~=%q", tc.name, err, env, tc.wantCode, tc.wantMsg)
		}
	}

	// 2. Always-denied ops fail closed at Layer 1 with write_not_permitted before DB writes.
	deniedOpCases := []struct {
		op         string
		wantReason string
	}{
		{"save-standing-authorization", planning.StandingAuthReasonProhibitedSelfEscalation},
		{"record-sync-coverage", planning.StandingAuthReasonProhibitedEvidenceMinting},
		{"save-household-mandate", planning.StandingAuthReasonProhibitedFinancialIntent},
		{"save-entry", planning.StandingAuthReasonUnpermittedUnderStandingAuth},
	}
	for _, tc := range deniedOpCases {
		env, err := runStandingAuthCLIJSON(
			t,
			[]string{"--json", "--db", dbPath, "--standing-auth-actor", "agent:bookkeeper", "--standing-auth-as-of", "2026-06-05", "ops", tc.op},
			`{}`,
		)
		if err == nil || env.OK || env.Error == nil || env.Error.Code != "write_not_permitted" || !strings.Contains(env.Error.Message, tc.wantReason) {
			t.Fatalf("denied op %s: got err=%v env=%+v, want write_not_permitted + %s", tc.op, err, env, tc.wantReason)
		}
	}

	// 3. Scoped CLI evaluate-authorization uses host-bound clock and rejects overrides.
	evalOK, err := runStandingAuthCLIJSON(
		t,
		[]string{"--json", "--db", dbPath, "--standing-auth-actor=agent:bookkeeper", "--standing-auth-as-of=2026-06-05T15:00:00Z", "ops", "evaluate-authorization"},
		`{"grantId":"`+grantID+`","actorId":"agent:bookkeeper","operationClass":"routine_proposal_commit","operationName":"commit-change-proposal","domains":["advisor-contact"]}`,
	)
	if err != nil || !evalOK.OK {
		t.Fatalf("scoped evaluate-authorization OK failed: err=%v env=%+v", err, evalOK)
	}
	var evalRes planning.EvaluateAuthorizationResult
	if err := json.Unmarshal(evalOK.Result, &evalRes); err != nil {
		t.Fatalf("unmarshal EvaluateAuthorizationResult: %v", err)
	}
	if evalRes.Decision != planning.StandingAuthDecisionAuthorized || evalRes.ResolvedAsOf != "2026-06-05" {
		t.Fatalf("scoped evaluate-authorization result = %+v, want authorized at 2026-06-05", evalRes)
	}

	evalOverride, err := runStandingAuthCLIJSON(
		t,
		[]string{"--json", "--db", dbPath, "--standing-auth-actor", "agent:bookkeeper", "--standing-auth-as-of", "2026-06-05", "ops", "evaluate-authorization"},
		`{"grantId":"`+grantID+`","actorId":"agent:bookkeeper","operationClass":"routine_proposal_commit","asOf":"2026-05-15"}`,
	)
	if err != nil || !evalOverride.OK {
		t.Fatalf("scoped evaluate-authorization override failed: err=%v env=%+v", err, evalOverride)
	}
	var overrideRes planning.EvaluateAuthorizationResult
	if err := json.Unmarshal(evalOverride.Result, &overrideRes); err != nil {
		t.Fatalf("unmarshal override result: %v", err)
	}
	if overrideRes.Decision != planning.StandingAuthDecisionDenied || !strings.Contains(strings.Join(overrideRes.ReasonCodes, ","), planning.StandingAuthReasonEvaluationDateOverrideProhibited) {
		t.Fatalf("override result = %+v, want denied with %s", overrideRes, planning.StandingAuthReasonEvaluationDateOverrideProhibited)
	}

	// 4. End-to-end CLI commit-change-proposal under standingAuth:
	//    - advisor-contact succeeds via scoped CLI
	//    - unscoped standingAuth fails closed with standing_auth_scope_required
	//    - document-ref fails closed with prohibited_evidence_minting
	//    - manual unscoped approvedBy remains 100% backward compatible
	stageAdvisorReq := `{
		"id":"prop-cli-adv",
		"title":"Update CPA via CLI",
		"proposedBy":"agent:bookkeeper",
		"effectiveAt":"2026-06-05",
		"operations":[{
			"op":"save-advisor-contact",
			"targetRef":{"domain":"advisor-contact","keyParts":["cpa-cli-1"]},
			"payload":{"id":"cpa-cli-1","name":"Jordan CPA","role":"cpa","linkedRefs":[]}
		}]
	}`
	if env, err := runStandingAuthCLIJSON(t, []string{"--json", "--db", dbPath, "--standing-auth-actor", "agent:bookkeeper", "--standing-auth-as-of", "2026-06-05", "ops", "stage-change-proposal"}, stageAdvisorReq); err != nil || !env.OK {
		t.Fatalf("scoped stage advisor-contact: err=%v env=%+v", err, env)
	}

	stateEnv, err := runStandingAuthCLIJSON(t, []string{"--json", "--db", dbPath, "ops", "household-state"}, `{}`)
	if err != nil || !stateEnv.OK {
		t.Fatalf("household-state: err=%v env=%+v", err, stateEnv)
	}
	var state planning.HouseholdState
	if err := json.Unmarshal(stateEnv.Result, &state); err != nil {
		t.Fatalf("unmarshal HouseholdState: %v", err)
	}

	commitAdvisorReq := `{
		"id":"prop-cli-adv",
		"expectedRevision":"1",
		"standingAuth":{
			"grantId":"` + grantID + `",
			"actorId":"agent:bookkeeper",
			"expectedSnapshotDigest":"` + state.Digest + `",
			"idempotencyKey":"cli-adv-1"
		}
	}`

	// Unscoped CLI call with standingAuth fails closed with standing_auth_scope_required.
	unscopedEnv, err := runStandingAuthCLIJSON(t, []string{"--json", "--db", dbPath, "ops", "commit-change-proposal"}, commitAdvisorReq)
	if err == nil || unscopedEnv.OK || unscopedEnv.Error == nil || unscopedEnv.Error.Code != "write_not_permitted" || !strings.Contains(unscopedEnv.Error.Message, planning.StandingAuthReasonScopeRequired) {
		t.Fatalf("unscoped standingAuth commit = (err=%v, env=%+v), want write_not_permitted + %s", err, unscopedEnv, planning.StandingAuthReasonScopeRequired)
	}

	// Scoped CLI call commits cleanly.
	scopedCommitEnv, err := runStandingAuthCLIJSON(
		t,
		[]string{"--json", "--db", dbPath, "--standing-auth-actor", "agent:bookkeeper", "--standing-auth-as-of", "2026-06-05T15:00:00Z", "ops", "commit-change-proposal"},
		commitAdvisorReq,
	)
	if err != nil || !scopedCommitEnv.OK {
		t.Fatalf("scoped CLI commit-change-proposal failed: err=%v env=%+v", err, scopedCommitEnv)
	}
	var commitRes planning.CommitChangeProposalResult
	if err := json.Unmarshal(scopedCommitEnv.Result, &commitRes); err != nil {
		t.Fatalf("unmarshal CommitChangeProposalResult: %v", err)
	}
	if commitRes.Proposal.Payload.StandingAuthID != grantID || commitRes.Proposal.Payload.StandingAuthRevision != "1" {
		t.Fatalf("unexpected CLI standingAuth commit result: %+v", commitRes.Proposal.Payload)
	}

	// Document-ref proposal denied under scoped CLI with prohibited_evidence_minting,
	// then committed cleanly by manual unscoped operator via approvedBy.
	stageDocReq := `{
		"id":"prop-cli-doc",
		"title":"Statement Document",
		"proposedBy":"agent:bookkeeper",
		"effectiveAt":"2026-06-05",
		"operations":[{
			"op":"save-document-ref",
			"targetRef":{"domain":"document-ref","keyParts":["doc-cli-1"]},
			"payload":{
				"id":"doc-cli-1",
				"title":"May Statement",
				"kind":"statement",
				"uri":"file:///vault/may.pdf",
				"sha256":"` + strings.Repeat("d", 64) + `",
				"effectiveDate":"2026-05-31",
				"linkedRefs":[]
			}
		}]
	}`
	if env, err := runStandingAuthCLIJSON(t, []string{"--json", "--db", dbPath, "ops", "stage-change-proposal"}, stageDocReq); err != nil || !env.OK {
		t.Fatalf("stage document-ref: err=%v env=%+v", err, env)
	}
	stateEnv2, _ := runStandingAuthCLIJSON(t, []string{"--json", "--db", dbPath, "ops", "household-state"}, `{}`)
	var state2 planning.HouseholdState
	_ = json.Unmarshal(stateEnv2.Result, &state2)

	docDeniedEnv, err := runStandingAuthCLIJSON(
		t,
		[]string{"--json", "--db", dbPath, "--standing-auth-actor", "agent:bookkeeper", "--standing-auth-as-of", "2026-06-05", "ops", "commit-change-proposal"},
		`{"id":"prop-cli-doc","expectedRevision":"1","standingAuth":{"grantId":"`+grantID+`","actorId":"agent:bookkeeper","expectedSnapshotDigest":"`+state2.Digest+`"}}`,
	)
	if err == nil || docDeniedEnv.OK || docDeniedEnv.Error == nil || docDeniedEnv.Error.Code != "write_not_permitted" || !strings.Contains(docDeniedEnv.Error.Message, planning.StandingAuthReasonProhibitedEvidenceMinting) {
		t.Fatalf("scoped CLI document-ref commit = (err=%v, env=%+v), want write_not_permitted + %s", err, docDeniedEnv, planning.StandingAuthReasonProhibitedEvidenceMinting)
	}

	manualCommitEnv, err := runStandingAuthCLIJSON(
		t,
		[]string{"--json", "--db", dbPath, "ops", "commit-change-proposal"},
		`{"id":"prop-cli-doc","expectedRevision":"1","approvedBy":["entity-alex"]}`,
	)
	if err != nil || !manualCommitEnv.OK {
		t.Fatalf("manual unscoped CLI commit-change-proposal failed: err=%v env=%+v", err, manualCommitEnv)
	}
}
