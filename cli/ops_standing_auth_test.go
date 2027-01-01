package cli

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/KameronKales/planfi-cli/planning"
)

// TestAllRegisteredWriteOpsClassifiedForStandingAuth is the bidirectional CI
// guard enforcing 1-to-1 parity between every registered write/action-dependent
// CLI operation and planning's canonical default-deny standing-auth registry
// (ADR-0007 INV-0007-02).
func TestAllRegisteredWriteOpsClassifiedForStandingAuth(t *testing.T) {
	byName := make(map[string]operationInfo, len(operationDefinitions))
	for _, op := range operationDefinitions {
		byName[op.Name] = op.operationInfo
	}

	// 1. Forward check: every registered write or action-dependent op MUST be
	// classified in planning.StandingAuthOpRegistryEntry.
	for _, op := range operationDefinitions {
		if op.HouseholdAccess == "read" || op.HouseholdAccess == "none" {
			continue
		}
		entry, ok := planning.StandingAuthOpRegistryEntry(op.Name)
		if !ok {
			t.Errorf("registered non-read operation %q (domain=%s access=%s) is missing from planning standingAuthOpRegistry", op.Name, op.Domain, op.HouseholdAccess)
			continue
		}
		if entry.Disposition == "" {
			t.Errorf("standingAuthOpRegistry entry for %q has empty disposition", op.Name)
		}
	}

	// 2. Reverse check: every entry in planning.StandingAuthRegisteredOps MUST
	// correspond to a currently registered non-read CLI operation (catches stale
	// registry entries and read->write / write->read drift).
	for _, regOp := range planning.StandingAuthRegisteredOps() {
		op, exists := byName[regOp]
		if !exists {
			t.Errorf("stale standingAuthOpRegistry entry %q: not registered in cli operationDefinitions", regOp)
			continue
		}
		if op.HouseholdAccess == "read" || op.HouseholdAccess == "none" {
			t.Errorf("standingAuthOpRegistry entry %q is registered with householdAccess=%q (read/none ops must not be in the write registry)", regOp, op.HouseholdAccess)
		}
	}
}

func TestStandingAuthGovernanceOpsRoundTrip(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "standing-auth-ops.sqlite")

	// Seed an active HouseholdEntity for approvedBy.
	if _, err := withHousehold(ctx, dbPath, func(h *planning.Household) (any, error) {
		return h.SaveHouseholdEntity(ctx, planning.SaveHouseholdEntityRequest{
			EffectiveAt: "2026-01-01",
			Payload: planning.HouseholdEntity{
				ID:          "entity-alex",
				Kind:        "person",
				DisplayName: "Alex",
			},
		})
	}); err != nil {
		t.Fatalf("SaveHouseholdEntity: %v", err)
	}

	// 1. save-standing-authorization
	saveReq := map[string]any{
		"effectiveAt": "2026-06-01",
		"payload": map[string]any{
			"id":               "auth-cli-1",
			"title":            "Routine Monthly Close",
			"authorizedActors": []string{"agent:closer"},
			"limits": map[string]any{
				string(planning.StandingAuthClassMonthlyClose): map[string]any{},
			},
			"permittedDomains":  []string{"close"},
			"permittedAccounts": []string{"bank:checking"},
			"requiredEvidence":  map[string]any{},
			"cumulativePeriod":  string(planning.StandingAuthPeriodMonthly),
			"effectiveFrom":     "2026-06-01",
			"expiresAt":         "2026-12-31",
			"prohibitedActions": planning.StandingAuthPermanentProhibitedActions(),
			"approvedBy":        []string{"entity-alex"},
		},
	}
	rawSave, _ := json.Marshal(saveReq)
	resSave, err, handled := dispatchStandingAuthOp(ctx, dbPath, "save-standing-authorization", rawSave)
	if !handled || err != nil {
		t.Fatalf("save-standing-authorization: handled=%v err=%v", handled, err)
	}
	savedEnv, ok := resSave.(planning.VersionedEnvelope[planning.StandingAuthorization])
	if !ok || savedEnv.Payload.ID != "auth-cli-1" || savedEnv.Revision != "1" {
		t.Fatalf("unexpected save result: %#v", resSave)
	}

	// 2. get-standing-authorization
	resGet, err, handled := dispatchStandingAuthOp(ctx, dbPath, "get-standing-authorization", []byte(`{"id":"auth-cli-1"}`))
	if !handled || err != nil {
		t.Fatalf("get-standing-authorization: handled=%v err=%v", handled, err)
	}
	gotEnv, ok := resGet.(planning.VersionedEnvelope[planning.StandingAuthorization])
	if !ok || gotEnv.Payload.ID != "auth-cli-1" {
		t.Fatalf("unexpected get result: %#v", resGet)
	}

	// 3. list-standing-authorizations
	resList, err, handled := dispatchStandingAuthOp(ctx, dbPath, "list-standing-authorizations", []byte(`{"actorId":"agent:closer"}`))
	if !handled || err != nil {
		t.Fatalf("list-standing-authorizations: handled=%v err=%v", handled, err)
	}
	listed, ok := resList.([]planning.VersionedEnvelope[planning.StandingAuthorization])
	if !ok || len(listed) != 1 || listed[0].Payload.ID != "auth-cli-1" {
		t.Fatalf("unexpected list result: %#v", resList)
	}

	// 4. evaluate-authorization
	evalRaw := []byte(`{"grantId":"auth-cli-1","actorId":"agent:closer","operationClass":"monthly_close","asOf":"2026-06-15","domains":["close"],"accounts":["bank:checking"]}`)
	resEval, err, handled := dispatchStandingAuthOp(ctx, dbPath, "evaluate-authorization", evalRaw)
	if !handled || err != nil {
		t.Fatalf("evaluate-authorization: handled=%v err=%v", handled, err)
	}
	evalRes, ok := resEval.(planning.EvaluateAuthorizationResult)
	if !ok || evalRes.Decision != planning.StandingAuthDecisionAuthorized || evalRes.TrustBoundaryNotice != planning.StandingAuthorizationTrustBoundaryNotice {
		t.Fatalf("unexpected evaluate-authorization result: %#v", resEval)
	}

	// 5. revoke-standing-authorization
	revokeRaw := []byte(`{"id":"auth-cli-1","expectedRevision":"1","revokedAt":"2026-06-20T12:00:00Z","revokedBy":"entity-alex","revocationReason":"rotation","effectiveAt":"2026-06-20"}`)
	resRevoke, err, handled := dispatchStandingAuthOp(ctx, dbPath, "revoke-standing-authorization", revokeRaw)
	if !handled || err != nil {
		t.Fatalf("revoke-standing-authorization: handled=%v err=%v", handled, err)
	}
	revEnv, ok := resRevoke.(planning.VersionedEnvelope[planning.StandingAuthorization])
	if !ok || revEnv.Revision != "2" || revEnv.Payload.RevokedAt == "" {
		t.Fatalf("unexpected revoke result: %#v", resRevoke)
	}
}
