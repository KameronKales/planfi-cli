package cli

import (
	"github.com/KameronKales/planfi-cli/planning"
)

func init() {
	for _, name := range []string{
		"save-standing-authorization",
		"get-standing-authorization",
		"list-standing-authorizations",
		"revoke-standing-authorization",
		"evaluate-authorization",
	} {
		opName := name
		registerOperationSchema(opName, func(root schema, request bool) {
			standingAuthContractSchema(root, opName, request)
		})
	}
}

var standingAuthClassEnum = []string{
	string(planning.StandingAuthClassStatementIngestion),
	string(planning.StandingAuthClassQuoteUpdate),
	string(planning.StandingAuthClassTransferPairing),
	string(planning.StandingAuthClassMerchantRuleApplication),
	string(planning.StandingAuthClassReconciliationExceptionSync),
	string(planning.StandingAuthClassRoutineProposalCommit),
	string(planning.StandingAuthClassMonthlyClose),
	string(planning.StandingAuthClassImmaterialRestatement),
}

var standingAuthDecisionEnum = []string{
	string(planning.StandingAuthDecisionAuthorized),
	string(planning.StandingAuthDecisionDenied),
	string(planning.StandingAuthDecisionAwaitingEvidence),
	string(planning.StandingAuthDecisionRequiresExplicitApproval),
}

var standingAuthCumulativePeriodEnum = []string{
	string(planning.StandingAuthPeriodMonthly),
	string(planning.StandingAuthPeriodQuarterly),
}

func standingAuthContractSchema(root schema, op string, request bool) {
	props, _ := root["properties"].(schema)
	if props == nil {
		return
	}
	switch op {
	case "save-standing-authorization":
		if request {
			if p, ok := props["payload"].(schema); ok {
				enrichStandingAuthPayloadSchema(p)
			}
		} else {
			if p, ok := props["payload"].(schema); ok {
				enrichStandingAuthPayloadSchema(p)
			}
		}
	case "get-standing-authorization":
		if request {
			if id, ok := props["id"].(schema); ok {
				id["minLength"] = 1
				id["maxLength"] = 64
			}
		} else {
			if p, ok := props["payload"].(schema); ok {
				enrichStandingAuthPayloadSchema(p)
			}
		}
	case "list-standing-authorizations":
		if request {
			if oc, ok := props["operationClass"].(schema); ok {
				oc["enum"] = standingAuthClassEnum
			}
		}
	case "revoke-standing-authorization":
		if request {
			if id, ok := props["id"].(schema); ok {
				id["minLength"] = 1
				id["maxLength"] = 64
			}
		} else {
			if p, ok := props["payload"].(schema); ok {
				enrichStandingAuthPayloadSchema(p)
			}
		}
	case "evaluate-authorization":
		if request {
			if oc, ok := props["operationClass"].(schema); ok {
				oc["enum"] = standingAuthClassEnum
			}
		} else {
			if d, ok := props["decision"].(schema); ok {
				d["enum"] = standingAuthDecisionEnum
			}
		}
	}
}

func standingAuthContextSchema() schema {
	return objectSchema(schema{
		"grantId": sharedCanonicalIDSchema(),
		"actorId": schema{
			"type":      "string",
			"minLength": 1,
			"maxLength": planning.StandingAuthMaxActorIDBytes,
			"pattern":   `^[\x21-\x7e]{1,128}$`,
		},
		"expectedSnapshotDigest": sharedSHA256HexSchema(),
		"idempotencyKey":         sharedNonBlankTextSchema(planning.StandingAuthMaxIdempotencyKeyBytes),
	}, "grantId", "actorId")
}

func enrichStandingAuthPayloadSchema(p schema) {
	props, _ := p["properties"].(schema)
	if props == nil {
		return
	}
	if cp, ok := props["cumulativePeriod"].(schema); ok {
		cp["enum"] = standingAuthCumulativePeriodEnum
	}
}
