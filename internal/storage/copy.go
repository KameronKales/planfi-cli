package storage

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/big"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Keep the existing verification receipt names independent of an adapter's tables.
// Parent collections (scenario, dataset, inventory) precede every referencing
// child collection so VerifyReader can validate cross-collection references in
// a single streaming pass.
type collection struct {
	name, receipt string
	since         int
}

var standingAuthCollections = []collection{
	{"standingauthorization", "standing_authorization", 26}, {"standingauthorizationrev", "standing_authorization_revision", 26},
	{"standingauthusage", "standing_auth_usage", 26}, {"standingauthusagerev", "standing_auth_usage_revision", 26},
}

var closePolicyCollections = []collection{
	{"closepolicy", "close_policy", 27}, {"closepolicyrev", "close_policy_revision", 27},
}

var collections = append(append([]collection{
	{"scenario", "scenario", 1}, {"assumption", "scenario_assumption", 1}, {"account", "scenario_account", 1},
	{"scenario_rev", "scenario_revision", 13},
	{"quote", "quote", 1}, {"quote_obs", "quote_observation", 13},
	{"original", "browser_backup", 1}, {"receipt", "import_receipt", 1},
	{"start", "history_start", 0}, {"budget", "plan", 0}, {"history", "plan_history", 0},
	{"reference", "reference_data", 3}, {"dataset", "review_dataset", 4}, {"review", "household_review", 4},
	{"hsareceipt", "hsa_receipt", 12}, {"hsareceipt_rev", "hsa_receipt_revision", 13},
	{"realestate", "real_estate_property", 11}, {"realestate_rev", "real_estate_property_revision", 13},
	{"equitygrant", "equity_grant", 10}, {"equitygrant_rev", "equity_grant_revision", 13},
	{"currency", "household_currency_record", 9}, {"currency_rev", "household_currency_revision", 13},
	{"inventory", "investment_account", 7}, {"valuation", "investment_valuation", 8}, {"investflow", "investment_flow", 8},
	{"transfer", "account_transfer", 5}, {"statement", "brokerage_statement", 5},
	{"householdentity", "household_entity", 14}, {"householdentityrev", "household_entity_revision", 14},
	{"estateinstrument", "estate_instrument", 14}, {"estateinstrumentrev", "estate_instrument_revision", 14},
	{"ownershipedge", "ownership_edge", 14}, {"ownershipedgerev", "ownership_edge_revision", 14},
	{"documentref", "document_ref", 15}, {"documentrefrev", "document_ref_revision", 15},
	{"advisorcontact", "advisor_contact", 15}, {"advisorcontactrev", "advisor_contact_revision", 15},
	{"otherasset", "other_asset", 16}, {"otherassetrev", "other_asset_revision", 16},
	{"insurancepolicy", "insurance_policy", 17}, {"insurancepolicyrev", "insurance_policy_revision", 17},
	{"householdmandate", "household_mandate", 18}, {"householdmandaterev", "household_mandate_revision", 18},
	{"changeproposal", "change_proposal", 19}, {"changeproposalrev", "change_proposal_revision", 19},
	{"decisionrecord", "decision_record", 19}, {"decisionrecordrev", "decision_record_revision", 19},
	{"exceptionstate", "exception_state", 19}, {"exceptionstaterev", "exception_state_revision", 19},
	{"monthlyclose", "monthly_close", 20}, {"monthlycloserev", "monthly_close_revision", 20},
	{"datasource", "data_source", 21}, {"datasourcerev", "data_source_revision", 21},
	{"synccoverage", "sync_coverage", 21}, {"synccoveragerev", "sync_coverage_revision", 21},
	{"sourcerecord", "source_record", 21}, {"sourcerecordrev", "source_record_revision", 21},
	{"householdgoal", "household_goal", 22}, {"householdgoalrev", "household_goal_revision", 22},
	{"householdlifeevent", "household_life_event", 22}, {"householdlifeeventrev", "household_life_event_revision", 22},
	{"baselineplan", "baseline_plan", 22}, {"baselineplanrev", "baseline_plan_revision", 22},
	{"taxyearposition", "tax_year_position", 23}, {"taxyearpositionrev", "tax_year_position_revision", 23},
	{"privatebusinessk1", "private_business_k1", 24}, {"privatebusinessk1rev", "private_business_k1_revision", 24},
	{"evidenceref", "evidence_ref", 25}, {"evidencerefrev", "evidence_ref_revision", 25},
	{"extractionintake", "extraction_intake", 25}, {"extractionintakerev", "extraction_intake_revision", 25},
}, standingAuthCollections...), closePolicyCollections...)

type revisionCollectionSpec struct {
	parentName           string
	parentReceipt        string
	entityPartCount      int
	strictCurrentHistory bool
}

var revisionCollections = map[string]revisionCollectionSpec{
	"quote_obs":                {parentName: "quote", parentReceipt: "quote", entityPartCount: 1},
	"scenario_rev":             {parentName: "scenario", parentReceipt: "scenario", entityPartCount: 1},
	"equitygrant_rev":          {parentName: "equitygrant", parentReceipt: "equity_grant", entityPartCount: 1},
	"realestate_rev":           {parentName: "realestate", parentReceipt: "real_estate_property", entityPartCount: 1},
	"hsareceipt_rev":           {parentName: "hsareceipt", parentReceipt: "hsa_receipt", entityPartCount: 1},
	"currency_rev":             {parentName: "currency", parentReceipt: "household_currency_record", entityPartCount: 2},
	"householdentityrev":       {parentName: "householdentity", parentReceipt: "household_entity", entityPartCount: 1, strictCurrentHistory: true},
	"estateinstrumentrev":      {parentName: "estateinstrument", parentReceipt: "estate_instrument", entityPartCount: 1, strictCurrentHistory: true},
	"ownershipedgerev":         {parentName: "ownershipedge", parentReceipt: "ownership_edge", entityPartCount: 1, strictCurrentHistory: true},
	"documentrefrev":           {parentName: "documentref", parentReceipt: "document_ref", entityPartCount: 1, strictCurrentHistory: true},
	"advisorcontactrev":        {parentName: "advisorcontact", parentReceipt: "advisor_contact", entityPartCount: 1, strictCurrentHistory: true},
	"otherassetrev":            {parentName: "otherasset", parentReceipt: "other_asset", entityPartCount: 1, strictCurrentHistory: true},
	"insurancepolicyrev":       {parentName: "insurancepolicy", parentReceipt: "insurance_policy", entityPartCount: 1, strictCurrentHistory: true},
	"householdmandaterev":      {parentName: "householdmandate", parentReceipt: "household_mandate", entityPartCount: 1, strictCurrentHistory: true},
	"changeproposalrev":        {parentName: "changeproposal", parentReceipt: "change_proposal", entityPartCount: 1, strictCurrentHistory: true},
	"decisionrecordrev":        {parentName: "decisionrecord", parentReceipt: "decision_record", entityPartCount: 1, strictCurrentHistory: true},
	"exceptionstaterev":        {parentName: "exceptionstate", parentReceipt: "exception_state", entityPartCount: 1, strictCurrentHistory: true},
	"monthlycloserev":          {parentName: "monthlyclose", parentReceipt: "monthly_close", entityPartCount: 1, strictCurrentHistory: true},
	"datasourcerev":            {parentName: "datasource", parentReceipt: "data_source", entityPartCount: 1, strictCurrentHistory: true},
	"synccoveragerev":          {parentName: "synccoverage", parentReceipt: "sync_coverage", entityPartCount: 1, strictCurrentHistory: true},
	"sourcerecordrev":          {parentName: "sourcerecord", parentReceipt: "source_record", entityPartCount: 1, strictCurrentHistory: true},
	"householdgoalrev":         {parentName: "householdgoal", parentReceipt: "household_goal", entityPartCount: 1, strictCurrentHistory: true},
	"householdlifeeventrev":    {parentName: "householdlifeevent", parentReceipt: "household_life_event", entityPartCount: 1, strictCurrentHistory: true},
	"baselineplanrev":          {parentName: "baselineplan", parentReceipt: "baseline_plan", entityPartCount: 1, strictCurrentHistory: true},
	"taxyearpositionrev":       {parentName: "taxyearposition", parentReceipt: "tax_year_position", entityPartCount: 1, strictCurrentHistory: true},
	"privatebusinessk1rev":     {parentName: "privatebusinessk1", parentReceipt: "private_business_k1", entityPartCount: 1, strictCurrentHistory: true},
	"evidencerefrev":           {parentName: "evidenceref", parentReceipt: "evidence_ref", entityPartCount: 1, strictCurrentHistory: true},
	"extractionintakerev":      {parentName: "extractionintake", parentReceipt: "extraction_intake", entityPartCount: 1, strictCurrentHistory: true},
	"standingauthorizationrev": {parentName: "standingauthorization", parentReceipt: "standing_authorization", entityPartCount: 1, strictCurrentHistory: true},
	"standingauthusagerev":     {parentName: "standingauthusage", parentReceipt: "standing_auth_usage", entityPartCount: 1, strictCurrentHistory: true},
	"closepolicyrev":           {parentName: "closepolicy", parentReceipt: "close_policy", entityPartCount: 1, strictCurrentHistory: true},
}

// IntegrityIssue describes one invalid JSON payload, malformed key, or broken
// cross-collection reference discovered while verifying a household snapshot.
type IntegrityIssue struct {
	Code       string   `json:"code"`
	Collection string   `json:"collection"`
	Key        []string `json:"key"`
	Field      string   `json:"field,omitempty"`
	Target     string   `json:"target,omitempty"`
	TargetKey  string   `json:"targetKey,omitempty"`
	Message    string   `json:"message"`
}

type jsonStringField struct {
	field    string
	nullable bool
}

var embeddedJSONFields = map[string][]jsonStringField{
	"assumption":               {{field: "value"}},
	"account":                  {{field: "assumptions"}},
	"budget":                   {{field: "payload"}},
	"history":                  {{field: "old_payload", nullable: true}, {field: "new_payload", nullable: true}},
	"statement":                {{field: "statement_json"}},
	"inventory":                {{field: "account_json"}},
	"valuation":                {{field: "account_json"}},
	"investflow":               {{field: "flow_json"}},
	"currency":                 {{field: "document"}},
	"equitygrant":              {{field: "grant_json"}},
	"realestate":               {{field: "property_json"}},
	"hsareceipt":               {{field: "receipt_json"}},
	"quote_obs":                {{field: "envelope_json"}},
	"scenario_rev":             {{field: "envelope_json"}},
	"equitygrant_rev":          {{field: "envelope_json"}},
	"realestate_rev":           {{field: "envelope_json"}},
	"hsareceipt_rev":           {{field: "envelope_json"}},
	"currency_rev":             {{field: "envelope_json"}},
	"householdentity":          {{field: "envelope_json"}},
	"householdentityrev":       {{field: "envelope_json"}},
	"estateinstrument":         {{field: "envelope_json"}},
	"estateinstrumentrev":      {{field: "envelope_json"}},
	"ownershipedge":            {{field: "envelope_json"}},
	"ownershipedgerev":         {{field: "envelope_json"}},
	"documentref":              {{field: "envelope_json"}},
	"documentrefrev":           {{field: "envelope_json"}},
	"advisorcontact":           {{field: "envelope_json"}},
	"advisorcontactrev":        {{field: "envelope_json"}},
	"otherasset":               {{field: "envelope_json"}},
	"otherassetrev":            {{field: "envelope_json"}},
	"insurancepolicy":          {{field: "envelope_json"}},
	"insurancepolicyrev":       {{field: "envelope_json"}},
	"householdmandate":         {{field: "envelope_json"}},
	"householdmandaterev":      {{field: "envelope_json"}},
	"changeproposal":           {{field: "envelope_json"}},
	"changeproposalrev":        {{field: "envelope_json"}},
	"decisionrecord":           {{field: "envelope_json"}},
	"decisionrecordrev":        {{field: "envelope_json"}},
	"exceptionstate":           {{field: "envelope_json"}},
	"exceptionstaterev":        {{field: "envelope_json"}},
	"monthlyclose":             {{field: "envelope_json"}},
	"monthlycloserev":          {{field: "envelope_json"}},
	"datasource":               {{field: "envelope_json"}},
	"datasourcerev":            {{field: "envelope_json"}},
	"synccoverage":             {{field: "envelope_json"}},
	"synccoveragerev":          {{field: "envelope_json"}},
	"sourcerecord":             {{field: "envelope_json"}},
	"sourcerecordrev":          {{field: "envelope_json"}},
	"householdgoal":            {{field: "envelope_json"}},
	"householdgoalrev":         {{field: "envelope_json"}},
	"householdlifeevent":       {{field: "envelope_json"}},
	"householdlifeeventrev":    {{field: "envelope_json"}},
	"baselineplan":             {{field: "envelope_json"}},
	"baselineplanrev":          {{field: "envelope_json"}},
	"taxyearposition":          {{field: "envelope_json"}},
	"taxyearpositionrev":       {{field: "envelope_json"}},
	"privatebusinessk1":        {{field: "envelope_json"}},
	"privatebusinessk1rev":     {{field: "envelope_json"}},
	"evidenceref":              {{field: "envelope_json"}},
	"evidencerefrev":           {{field: "envelope_json"}},
	"extractionintake":         {{field: "envelope_json"}},
	"extractionintakerev":      {{field: "envelope_json"}},
	"standingauthorization":    {{field: "envelope_json"}},
	"standingauthorizationrev": {{field: "envelope_json"}},
	"standingauthusage":        {{field: "envelope_json"}},
	"standingauthusagerev":     {{field: "envelope_json"}},
	"closepolicy":              {{field: "envelope_json"}},
	"closepolicyrev":           {{field: "envelope_json"}},
}

// VerifyReader validates JSON payloads and cross-collection referential
// integrity across all logical collections visible at schemaVersion in one
// read-only snapshot. Storage read errors are returned as error; data
// integrity violations are returned in deterministic order in issues.
func VerifyReader(r Reader, schemaVersion int) (map[string]int64, []IntegrityIssue, error) {
	return verifyCollections(r, schemaVersion, collections)
}

func verifyCollections(r Reader, schemaVersion int, selected []collection) (map[string]int64, []IntegrityIssue, error) {
	records := make(map[string]int64, len(selected))
	issues := []IntegrityIssue{}
	scenarios := map[string]struct{}{}
	datasets := map[string]struct{}{}
	inventories := map[string]struct{}{}
	currentEntities := map[string]map[string]struct{}{
		"quote":                 {},
		"scenario":              {},
		"equitygrant":           {},
		"realestate":            {},
		"hsareceipt":            {},
		"currency":              {},
		"householdentity":       {},
		"estateinstrument":      {},
		"ownershipedge":         {},
		"documentref":           {},
		"advisorcontact":        {},
		"otherasset":            {},
		"insurancepolicy":       {},
		"householdmandate":      {},
		"changeproposal":        {},
		"decisionrecord":        {},
		"exceptionstate":        {},
		"monthlyclose":          {},
		"datasource":            {},
		"synccoverage":          {},
		"sourcerecord":          {},
		"householdgoal":         {},
		"householdlifeevent":    {},
		"baselineplan":          {},
		"taxyearposition":       {},
		"privatebusinessk1":     {},
		"evidenceref":           {},
		"extractionintake":      {},
		"standingauthorization": {},
		"standingauthusage":     {},
		"closepolicy":           {},
	}
	c1Current := map[string]map[string]c1CurrentState{
		"householdentity":       {},
		"estateinstrument":      {},
		"ownershipedge":         {},
		"documentref":           {},
		"advisorcontact":        {},
		"otherasset":            {},
		"insurancepolicy":       {},
		"householdmandate":      {},
		"changeproposal":        {},
		"decisionrecord":        {},
		"exceptionstate":        {},
		"monthlyclose":          {},
		"datasource":            {},
		"synccoverage":          {},
		"sourcerecord":          {},
		"householdgoal":         {},
		"householdlifeevent":    {},
		"baselineplan":          {},
		"taxyearposition":       {},
		"privatebusinessk1":     {},
		"evidenceref":           {},
		"extractionintake":      {},
		"standingauthorization": {},
		"standingauthusage":     {},
		"closepolicy":           {},
	}
	activeHouseholdEntities := map[string]struct{}{}

	grantPeriods := make(standingAuthGrantPeriods)
	for _, c := range selected {
		if schemaVersion < c.since {
			continue
		}
		name := c.name
		receipt := c.receipt
		expectedParts := len(relations["v1/"+name].keys)
		revSpec, isRevCollection := revisionCollections[name]
		var latestByEntity map[string]latestRevisionState
		var revisionsByEntity map[string]map[int64]c1RevisionEntry
		if isRevCollection {
			latestByEntity = map[string]latestRevisionState{}
			if revSpec.strictCurrentHistory {
				revisionsByEntity = map[string]map[int64]c1RevisionEntry{}
			}
		}
		var count int64
		err := walk(r, name, func(row Record) error {
			count++
			parts := slices.Clone(row.Parts)
			if parts == nil {
				parts = []string{}
			}
			if !validStandingAuthKey(name, parts, expectedParts) {
				issues = append(issues, IntegrityIssue{Code: "invalid_key", Collection: receipt, Message: "invalid standing authorization record key"})
				return nil
			}
			if !validClosePolicyKey(name, parts, expectedParts) {
				issues = append(issues, IntegrityIssue{Code: "invalid_key", Collection: receipt, Message: "invalid close policy record key"})
				return nil
			}
			if expectedParts > 0 && len(parts) != expectedParts {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_key",
					Collection: receipt,
					Key:        parts,
					Message:    fmt.Sprintf("%s %s has %d key parts, want %d", receipt, formatRecordKey(parts), len(parts), expectedParts),
				})
			} else if name == "history" && len(parts) == 1 {
				if _, err := ParseRevisionKey(parts[0]); err != nil {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_key",
						Collection: receipt,
						Key:        parts,
						Message:    fmt.Sprintf("%s %s must be a 20-digit zero-padded positive sequence key", receipt, formatRecordKey(parts)),
					})
				}
			} else if name == "start" && len(parts) == 1 && parts[0] != "1" {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_key",
					Collection: receipt,
					Key:        parts,
					Message:    fmt.Sprintf("%s %s must use canonical singleton key \"1\"", receipt, formatRecordKey(parts)),
				})
			}

			switch name {
			case "scenario":
				if len(parts) == 1 && parts[0] != "" {
					scenarios[parts[0]] = struct{}{}
					currentEntities["scenario"][entityKeyID(parts)] = struct{}{}
				}
			case "dataset":
				if len(parts) == 1 && parts[0] != "" {
					datasets[parts[0]] = struct{}{}
				}
			case "inventory":
				if len(parts) == 1 && parts[0] != "" {
					inventories[parts[0]] = struct{}{}
				}
			case "quote", "equitygrant", "realestate", "hsareceipt", "currency":
				if len(parts) == expectedParts {
					currentEntities[name][entityKeyID(parts)] = struct{}{}
				}
			case "householdentity", "estateinstrument", "ownershipedge", "documentref", "advisorcontact", "otherasset", "insurancepolicy", "householdmandate", "changeproposal", "decisionrecord", "exceptionstate", "monthlyclose", "datasource", "synccoverage", "sourcerecord", "householdgoal", "householdlifeevent", "baselineplan", "taxyearposition", "privatebusinessk1", "evidenceref", "extractionintake", "standingauthorization", "standingauthusage", "closepolicy":
				if len(parts) == expectedParts {
					currentEntities[name][entityKeyID(parts)] = struct{}{}
				}
			}

			var fields map[string]json.RawMessage
			embeddedBad := false
			if !json.Valid(row.Value) || json.Unmarshal(row.Value, &fields) != nil || fields == nil {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Message:    fmt.Sprintf("invalid %s JSON record at %s", receipt, formatRecordKey(parts)),
				})
				fields = nil
			} else {
				for _, spec := range embeddedJSONFields[name] {
					if issue, bad := checkEmbeddedJSONField(receipt, parts, fields, spec); bad {
						issues = append(issues, issue)
						embeddedBad = true
					}
				}
			}

			if isRevCollection {
				if revSpec.strictCurrentHistory {
					issues = append(issues, validateC1RevisionKey(name, receipt, parts, expectedParts)...)
				}
				revInfo, revIssues := validateRevisionRow(receipt, parts, fields, expectedParts, embeddedBad)
				issues = append(issues, revIssues...)
				if revInfo.valid {
					eParts := parts[:revSpec.entityPartCount]
					eKey := entityKeyID(eParts)
					prev, seen := latestByEntity[eKey]
					if !seen || revInfo.rev > prev.rev {
						latestByEntity[eKey] = latestRevisionState{
							rev:         revInfo.rev,
							parts:       parts,
							entityParts: eParts,
							status:      revInfo.status,
						}
					}
					if revSpec.strictCurrentHistory {
						if revisionsByEntity[eKey] == nil {
							revisionsByEntity[eKey] = map[int64]c1RevisionEntry{}
						}
						revisionsByEntity[eKey][revInfo.rev] = c1RevisionEntry{
							status:    revInfo.status,
							envDigest: revInfo.envDigest,
							parts:     parts,
						}
						switch name {
						case "ownershipedgerev":
							if revInfo.status == EnvelopeStatusActive && revInfo.schemaVersion == 1 {
								issues = append(issues, validateOwnershipEdgePayload(receipt, parts, eParts[0], revInfo.rawPayload, nil)...)
							}
						case "documentrefrev":
							if revInfo.status == EnvelopeStatusActive && revInfo.schemaVersion == 1 {
								issues = append(issues, validateDocumentRefPayload(receipt, parts, revInfo.rawPayload)...)
							}
						case "advisorcontactrev":
							if revInfo.status == EnvelopeStatusActive && revInfo.schemaVersion == 1 {
								issues = append(issues, validateAdvisorContactPayload(receipt, parts, revInfo.rawPayload)...)
							}
						case "otherassetrev":
							if revInfo.status == EnvelopeStatusActive && revInfo.schemaVersion == 1 {
								issues = append(issues, validateOtherAssetPayload(receipt, parts, revInfo.rawPayload)...)
							}
						case "insurancepolicyrev":
							if revInfo.schemaVersion > 1 {
								issues = append(issues, IntegrityIssue{
									Code:       "invalid_json",
									Collection: receipt,
									Key:        parts,
									Field:      "envelope_json",
									Message:    fmt.Sprintf("invalid %s.envelope_json at %s: unsupported schemaVersion %d (max supported 1)", receipt, formatRecordKey(parts), revInfo.schemaVersion),
								})
							} else if revInfo.status == EnvelopeStatusActive && revInfo.schemaVersion == 1 {
								issues = append(issues, validateInsurancePolicyPayload(receipt, parts, revInfo.rawPayload)...)
							}
						case "householdmandaterev":
							if revInfo.schemaVersion > 1 {
								issues = append(issues, IntegrityIssue{
									Code:       "invalid_json",
									Collection: receipt,
									Key:        parts,
									Field:      "envelope_json",
									Message:    fmt.Sprintf("invalid %s.envelope_json at %s: unsupported schemaVersion %d (max supported 1)", receipt, formatRecordKey(parts), revInfo.schemaVersion),
								})
							} else if revInfo.status == EnvelopeStatusActive && revInfo.schemaVersion == 1 {
								issues = append(issues, validateHouseholdMandatePayload(receipt, parts, revInfo.rawPayload)...)
							}
						case "changeproposalrev":
							if revInfo.schemaVersion > 1 {
								issues = append(issues, IntegrityIssue{
									Code:       "invalid_json",
									Collection: receipt,
									Key:        parts,
									Field:      "envelope_json",
									Message:    fmt.Sprintf("invalid %s.envelope_json at %s: unsupported schemaVersion %d (max supported 1)", receipt, formatRecordKey(parts), revInfo.schemaVersion),
								})
							} else if revInfo.status == EnvelopeStatusActive && revInfo.schemaVersion == 1 {
								issues = append(issues, validateChangeProposalPayload(receipt, parts, revInfo.rawPayload)...)
							}
						case "decisionrecordrev":
							if revInfo.schemaVersion > 1 {
								issues = append(issues, IntegrityIssue{
									Code:       "invalid_json",
									Collection: receipt,
									Key:        parts,
									Field:      "envelope_json",
									Message:    fmt.Sprintf("invalid %s.envelope_json at %s: unsupported schemaVersion %d (max supported 1)", receipt, formatRecordKey(parts), revInfo.schemaVersion),
								})
							} else if revInfo.status == EnvelopeStatusActive && revInfo.schemaVersion == 1 {
								issues = append(issues, validateDecisionRecordPayload(receipt, parts, revInfo.rawPayload)...)
							}
						case "exceptionstaterev":
							if revInfo.schemaVersion > 1 {
								issues = append(issues, IntegrityIssue{
									Code:       "invalid_json",
									Collection: receipt,
									Key:        parts,
									Field:      "envelope_json",
									Message:    fmt.Sprintf("invalid %s.envelope_json at %s: unsupported schemaVersion %d (max supported 1)", receipt, formatRecordKey(parts), revInfo.schemaVersion),
								})
							} else if revInfo.status == EnvelopeStatusActive && revInfo.schemaVersion == 1 {
								issues = append(issues, validateExceptionStatePayload(receipt, parts, revInfo.rawPayload)...)
							}
						case "monthlycloserev":
							if revInfo.schemaVersion > 1 {
								issues = append(issues, IntegrityIssue{
									Code:       "invalid_json",
									Collection: receipt,
									Key:        parts,
									Field:      "envelope_json",
									Message:    fmt.Sprintf("invalid %s.envelope_json at %s: unsupported schemaVersion %d (max supported 1)", receipt, formatRecordKey(parts), revInfo.schemaVersion),
								})
							} else if revInfo.status == EnvelopeStatusActive && revInfo.schemaVersion == 1 {
								issues = append(issues, validateMonthlyClosePayload(receipt, parts, revInfo.rev, revInfo.rawPayload)...)
							}
						case "datasourcerev":
							if revInfo.schemaVersion > 1 {
								issues = append(issues, IntegrityIssue{
									Code:       "invalid_json",
									Collection: receipt,
									Key:        parts,
									Field:      "envelope_json",
									Message:    fmt.Sprintf("invalid %s.envelope_json at %s: unsupported schemaVersion %d (max supported 1)", receipt, formatRecordKey(parts), revInfo.schemaVersion),
								})
							} else if revInfo.status == EnvelopeStatusActive && revInfo.schemaVersion == 1 {
								issues = append(issues, validateDataSourcePayload(receipt, parts, revInfo.rawPayload)...)
							}
						case "synccoveragerev":
							if revInfo.schemaVersion > 1 {
								issues = append(issues, IntegrityIssue{
									Code:       "invalid_json",
									Collection: receipt,
									Key:        parts,
									Field:      "envelope_json",
									Message:    fmt.Sprintf("invalid %s.envelope_json at %s: unsupported schemaVersion %d (max supported 1)", receipt, formatRecordKey(parts), revInfo.schemaVersion),
								})
							} else if revInfo.status == EnvelopeStatusActive && revInfo.schemaVersion == 1 {
								issues = append(issues, validateSyncCoveragePayload(receipt, parts, revInfo.rawPayload)...)
							}
						case "sourcerecordrev":
							if revInfo.schemaVersion > 1 {
								issues = append(issues, IntegrityIssue{
									Code:       "invalid_json",
									Collection: receipt,
									Key:        parts,
									Field:      "envelope_json",
									Message:    fmt.Sprintf("invalid %s.envelope_json at %s: unsupported schemaVersion %d (max supported 1)", receipt, formatRecordKey(parts), revInfo.schemaVersion),
								})
							} else if revInfo.status == EnvelopeStatusActive && revInfo.schemaVersion == 1 {
								issues = append(issues, validateSourceRecordPayload(receipt, parts, revInfo.rawPayload)...)
							}
						case "householdgoalrev":
							if revInfo.schemaVersion > 1 {
								issues = append(issues, IntegrityIssue{
									Code:       "invalid_json",
									Collection: receipt,
									Key:        parts,
									Field:      "envelope_json",
									Message:    fmt.Sprintf("invalid %s.envelope_json at %s: unsupported schemaVersion %d (max supported 1)", receipt, formatRecordKey(parts), revInfo.schemaVersion),
								})
							} else if revInfo.status == EnvelopeStatusActive && revInfo.schemaVersion == 1 {
								issues = append(issues, validateHouseholdGoalPayload(receipt, parts, revInfo.rawPayload)...)
							}
						case "householdlifeeventrev":
							if revInfo.schemaVersion > 1 {
								issues = append(issues, IntegrityIssue{
									Code:       "invalid_json",
									Collection: receipt,
									Key:        parts,
									Field:      "envelope_json",
									Message:    fmt.Sprintf("invalid %s.envelope_json at %s: unsupported schemaVersion %d (max supported 1)", receipt, formatRecordKey(parts), revInfo.schemaVersion),
								})
							} else if revInfo.status == EnvelopeStatusActive && revInfo.schemaVersion == 1 {
								issues = append(issues, validateHouseholdLifeEventPayload(receipt, parts, revInfo.rawPayload)...)
							}
						case "baselineplanrev":
							if revInfo.schemaVersion > 1 {
								issues = append(issues, IntegrityIssue{
									Code:       "invalid_json",
									Collection: receipt,
									Key:        parts,
									Field:      "envelope_json",
									Message:    fmt.Sprintf("invalid %s.envelope_json at %s: unsupported schemaVersion %d (max supported 1)", receipt, formatRecordKey(parts), revInfo.schemaVersion),
								})
							} else if revInfo.status == EnvelopeStatusActive && revInfo.schemaVersion == 1 {
								issues = append(issues, validateBaselinePlanPayload(receipt, parts, revInfo.rawPayload)...)
							}
						case "taxyearpositionrev":
							if revInfo.schemaVersion > 1 {
								issues = append(issues, IntegrityIssue{
									Code:       "invalid_json",
									Collection: receipt,
									Key:        parts,
									Field:      "envelope_json",
									Message:    fmt.Sprintf("invalid %s.envelope_json at %s: unsupported schemaVersion %d (max supported 1)", receipt, formatRecordKey(parts), revInfo.schemaVersion),
								})
							} else if revInfo.status == EnvelopeStatusActive && revInfo.schemaVersion == 1 {
								issues = append(issues, validateTaxYearPositionPayload(receipt, parts, revInfo.rawPayload)...)
							}
						case "privatebusinessk1rev":
							if revInfo.schemaVersion > 1 {
								issues = append(issues, IntegrityIssue{
									Code:       "invalid_json",
									Collection: receipt,
									Key:        parts,
									Field:      "envelope_json",
									Message:    fmt.Sprintf("invalid %s.envelope_json at %s: unsupported schemaVersion %d (max supported 1)", receipt, formatRecordKey(parts), revInfo.schemaVersion),
								})
							} else if revInfo.status == EnvelopeStatusActive && revInfo.schemaVersion == 1 {
								issues = append(issues, validatePrivateBusinessK1Payload(receipt, parts, revInfo.rawPayload)...)
							}
						case "evidencerefrev":
							if revInfo.schemaVersion > 1 {
								issues = append(issues, IntegrityIssue{
									Code:       "invalid_json",
									Collection: receipt,
									Key:        parts,
									Field:      "envelope_json",
									Message:    fmt.Sprintf("invalid %s.envelope_json at %s: unsupported schemaVersion %d (max supported 1)", receipt, formatRecordKey(parts), revInfo.schemaVersion),
								})
							} else if revInfo.status == EnvelopeStatusActive && revInfo.schemaVersion == 1 {
								issues = append(issues, validateEvidenceRefPayload(receipt, parts, revInfo.rawPayload)...)
							}
						case "extractionintakerev":
							if revInfo.schemaVersion > 1 {
								issues = append(issues, IntegrityIssue{
									Code:       "invalid_json",
									Collection: receipt,
									Key:        parts,
									Field:      "envelope_json",
									Message:    fmt.Sprintf("invalid %s.envelope_json at %s: unsupported schemaVersion %d (max supported 1)", receipt, formatRecordKey(parts), revInfo.schemaVersion),
								})
							} else if revInfo.status == EnvelopeStatusActive && revInfo.schemaVersion == 1 {
								issues = append(issues, validateExtractionIntakePayload(receipt, parts, revInfo.rawPayload)...)
							}
						case "standingauthorizationrev", "standingauthusagerev":
							issues = append(issues, grantPeriods.validateRevision(name, receipt, parts, revInfo)...)
						case "closepolicyrev":
							issues = append(issues, validateClosePolicyRevisionPayload(receipt, parts, revInfo)...)
						}
					}
				}
				return nil
			}

			switch name {
			case "householdentity", "estateinstrument", "ownershipedge", "documentref", "advisorcontact", "otherasset", "insurancepolicy", "householdmandate", "changeproposal", "decisionrecord", "exceptionstate", "monthlyclose", "datasource", "synccoverage", "sourcerecord", "householdgoal", "householdlifeevent", "baselineplan", "taxyearposition", "privatebusinessk1", "evidenceref", "extractionintake", "standingauthorization", "standingauthusage", "closepolicy":
				curState, curIssues := validateC1CurrentRow(name, receipt, parts, fields, expectedParts, embeddedBad, activeHouseholdEntities)
				issues = append(issues, curIssues...)
				if len(parts) == expectedParts {
					eKey := entityKeyID(parts)
					c1Current[name][eKey] = curState
					if name == "householdentity" && curState.isActive && parts[0] != "" {
						activeHouseholdEntities[parts[0]] = struct{}{}
					}
				}
			case "assumption", "account", "statement":
				if len(parts) >= 1 {
					if _, ok := scenarios[parts[0]]; !ok {
						issues = append(issues, orphanIssue(receipt, parts, "", "scenario", parts[0]))
					}
				}
			case "review":
				if len(parts) >= 1 {
					if _, ok := scenarios[parts[0]]; !ok {
						issues = append(issues, orphanIssue(receipt, parts, "", "scenario", parts[0]))
					}
				}
				if fields != nil {
					if issue, bad := checkFieldRef(receipt, parts, fields, "history_digest", "review_dataset", datasets); bad {
						issues = append(issues, issue)
					}
				}
			case "transfer":
				if fields != nil {
					if issue, bad := checkFieldRef(receipt, parts, fields, "scenario_id", "scenario", scenarios); bad {
						issues = append(issues, issue)
					}
				}
			case "valuation":
				if len(parts) >= 1 {
					if _, ok := inventories[parts[0]]; !ok {
						issues = append(issues, orphanIssue(receipt, parts, "", "investment_account", parts[0]))
					}
				}
			}
			return nil
		})
		if err != nil {
			return nil, nil, err
		}
		if isRevCollection {
			if revSpec.strictCurrentHistory {
				issues = append(issues, checkStrictCurrentHistory(receipt, revSpec, c1Current[revSpec.parentName], latestByEntity, revisionsByEntity)...)
			} else {
				parents := currentEntities[revSpec.parentName]
				for eKey, state := range latestByEntity {
					_, existsInCurrent := parents[eKey]
					targetKey := formatTargetKey(state.entityParts)
					switch state.status {
					case EnvelopeStatusActive:
						if !existsInCurrent {
							issues = append(issues, orphanIssue(receipt, state.parts, "", revSpec.parentReceipt, targetKey))
						}
					case EnvelopeStatusTombstoned:
						if existsInCurrent {
							issues = append(issues, tombstoneCurrentMismatchIssue(receipt, state.parts, revSpec.parentReceipt, targetKey))
						}
					}
				}
			}
		}
		records[receipt] = count
	}

	sort.Slice(issues, func(i, j int) bool {
		a, b := issues[i], issues[j]
		if a.Collection != b.Collection {
			return a.Collection < b.Collection
		}
		if cmp := slices.Compare(a.Key, b.Key); cmp != 0 {
			return cmp < 0
		}
		if a.Code != b.Code {
			return a.Code < b.Code
		}
		if a.Field != b.Field {
			return a.Field < b.Field
		}
		if a.Target != b.Target {
			return a.Target < b.Target
		}
		return a.TargetKey < b.TargetKey
	})
	return records, issues, nil
}

func checkEmbeddedJSONField(receipt string, parts []string, fields map[string]json.RawMessage, spec jsonStringField) (IntegrityIssue, bool) {
	raw, exists := fields[spec.field]
	trimmed := bytes.TrimSpace(raw)
	if !exists || len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		if spec.nullable {
			return IntegrityIssue{}, false
		}
		return IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      spec.field,
			Message:    fmt.Sprintf("invalid %s.%s JSON payload at %s", receipt, spec.field, formatRecordKey(parts)),
		}, true
	}
	var payload string
	if err := json.Unmarshal(trimmed, &payload); err != nil || !json.Valid([]byte(payload)) {
		return IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      spec.field,
			Message:    fmt.Sprintf("invalid %s.%s JSON payload at %s", receipt, spec.field, formatRecordKey(parts)),
		}, true
	}
	return IntegrityIssue{}, false
}

func checkFieldRef(receipt string, parts []string, fields map[string]json.RawMessage, field, target string, valid map[string]struct{}) (IntegrityIssue, bool) {
	raw, exists := fields[field]
	trimmed := bytes.TrimSpace(raw)
	if !exists || len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return orphanIssue(receipt, parts, field, target, ""), true
	}
	var ref string
	if err := json.Unmarshal(trimmed, &ref); err != nil {
		return IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      field,
			Message:    fmt.Sprintf("invalid %s.%s reference value at %s", receipt, field, formatRecordKey(parts)),
		}, true
	}
	if ref == "" {
		return orphanIssue(receipt, parts, field, target, ""), true
	}
	if _, ok := valid[ref]; !ok {
		return orphanIssue(receipt, parts, field, target, ref), true
	}
	return IntegrityIssue{}, false
}

func orphanIssue(receipt string, parts []string, field, target, targetKey string) IntegrityIssue {
	var msg string
	if field != "" {
		msg = fmt.Sprintf("%s %s field %s references missing %s %q", receipt, formatRecordKey(parts), field, target, targetKey)
	} else {
		msg = fmt.Sprintf("%s %s references missing %s %q", receipt, formatRecordKey(parts), target, targetKey)
	}
	return IntegrityIssue{
		Code:       "orphan_reference",
		Collection: receipt,
		Key:        parts,
		Field:      field,
		Target:     target,
		TargetKey:  targetKey,
		Message:    msg,
	}
}

func tombstoneCurrentMismatchIssue(receipt string, parts []string, target, targetKey string) IntegrityIssue {
	return IntegrityIssue{
		Code:       "tombstone_current_mismatch",
		Collection: receipt,
		Key:        parts,
		Target:     target,
		TargetKey:  targetKey,
		Message:    fmt.Sprintf("%s %s highest revision is tombstoned but %s %q still exists", receipt, formatRecordKey(parts), target, targetKey),
	}
}

type latestRevisionState struct {
	rev         int64
	parts       []string
	entityParts []string
	status      EnvelopeStatus
}

func entityKeyID(parts []string) string {
	return strings.Join(parts, "\x00")
}

func formatTargetKey(parts []string) string {
	return strings.Join(parts, "/")
}

func parseExactPositiveInt64(raw json.RawMessage) (int64, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] < '1' || trimmed[0] > '9' {
		return 0, errors.New("revision must be a positive integer")
	}
	for i := 1; i < len(trimmed); i++ {
		if trimmed[i] < '0' || trimmed[i] > '9' {
			return 0, errors.New("revision must be a positive integer")
		}
	}
	n, err := strconv.ParseInt(string(trimmed), 10, 64)
	if err != nil || n <= 0 {
		return 0, errors.New("revision must be a positive int64")
	}
	return n, nil
}

type validatedRevision struct {
	rev           int64
	status        EnvelopeStatus
	schemaVersion int
	envDigest     [32]byte
	rawPayload    json.RawMessage
	valid         bool
}

type c1CurrentState struct {
	parts         []string
	rev           int64
	hasRev        bool
	isActive      bool
	schemaVersion int
	envDigest     [32]byte
	hasDigest     bool
}

type c1RevisionEntry struct {
	status    EnvelopeStatus
	envDigest [32]byte
	parts     []string
}

func canonicalEnvelopeDigest(raw []byte) ([32]byte, bool) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return [32]byte{}, false
	}
	canon, err := json.Marshal(v)
	if err != nil {
		return [32]byte{}, false
	}
	return sha256.Sum256(canon), true
}

func envelopeErrorMessage(receipt string, parts []string, err error) string {
	switch receipt {
	case "standing_authorization", "standing_authorization_revision", "standing_auth_usage", "standing_auth_usage_revision", "close_policy", "close_policy_revision":
		return fmt.Sprintf("invalid %s.envelope_json at %s", receipt, formatRecordKey(parts))
	default:
		return fmt.Sprintf("invalid %s.envelope_json at %s: %v", receipt, formatRecordKey(parts), err)
	}
}

func validateRevisionRow(
	receipt string,
	parts []string,
	fields map[string]json.RawMessage,
	expectedParts int,
	embeddedBad bool,
) (validatedRevision, []IntegrityIssue) {
	var issues []IntegrityIssue
	var revKey int64
	var revKeyStr string
	keyValid := false

	if len(parts) == expectedParts {
		revKeyStr = parts[len(parts)-1]
		parsed, err := ParseRevisionKey(revKeyStr)
		if err != nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_key",
				Collection: receipt,
				Key:        parts,
				Message:    fmt.Sprintf("%s %s has invalid revision_key: %v", receipt, formatRecordKey(parts), err),
			})
		} else {
			revKey = parsed
			keyValid = true
		}
	}

	if fields == nil {
		return validatedRevision{}, issues
	}

	revCol, revColErr := parseExactPositiveInt64(fields["revision"])
	if revColErr != nil {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "revision",
			Message:    fmt.Sprintf("invalid %s.revision at %s: %v", receipt, formatRecordKey(parts), revColErr),
		})
	} else if keyValid && revCol != revKey {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_key",
			Collection: receipt,
			Key:        parts,
			Field:      "revision",
			Message:    fmt.Sprintf("%s %s revision %d does not match revision_key %q", receipt, formatRecordKey(parts), revCol, revKeyStr),
		})
	}

	if embeddedBad {
		return validatedRevision{}, issues
	}

	var envStr string
	if err := json.Unmarshal(bytes.TrimSpace(fields["envelope_json"]), &envStr); err != nil {
		return validatedRevision{}, issues
	}
	rawEnv := []byte(envStr)
	if !utf8.Valid(rawEnv) {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "envelope_json",
			Message:    fmt.Sprintf("invalid %s.envelope_json at %s: must be valid UTF-8", receipt, formatRecordKey(parts)),
		})
		return validatedRevision{}, issues
	}

	hdr, rawPayload, hasPayload, hasSchemaVersion, err := decodeRawEnvelope(rawEnv)
	if err != nil {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "envelope_json",
			Message:    envelopeErrorMessage(receipt, parts, err),
		})
		return validatedRevision{}, issues
	}
	if !hasSchemaVersion || hdr.SchemaVersion < 1 {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "envelope_json",
			Message:    fmt.Sprintf("invalid %s.envelope_json at %s: schemaVersion must be >= 1", receipt, formatRecordKey(parts)),
		})
		return validatedRevision{}, issues
	}
	if err := validateEnvelopeFields(
		hdr.Revision,
		hdr.Status,
		hdr.EffectiveAt,
		hdr.RecordedAt,
		hdr.ActorEntityID,
		hdr.SourceDocID,
		hdr.ProposalID,
	); err != nil {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "envelope_json",
			Message:    envelopeErrorMessage(receipt, parts, err),
		})
		return validatedRevision{}, issues
	}

	trimmedPayload := bytes.TrimSpace(rawPayload)
	if hdr.Status == EnvelopeStatusActive {
		if !hasPayload || len(trimmedPayload) == 0 || bytes.Equal(trimmedPayload, []byte("null")) || !utf8.Valid(trimmedPayload) || !json.Valid(trimmedPayload) {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "envelope_json",
				Message:    fmt.Sprintf("invalid %s.envelope_json at %s: active envelope requires non-null valid JSON payload", receipt, formatRecordKey(parts)),
			})
			return validatedRevision{}, issues
		}
	} else if hasPayload && len(trimmedPayload) > 0 && (!utf8.Valid(trimmedPayload) || !json.Valid(trimmedPayload)) {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "envelope_json",
			Message:    fmt.Sprintf("invalid %s.envelope_json at %s: tombstoned envelope payload must be valid JSON", receipt, formatRecordKey(parts)),
		})
		return validatedRevision{}, issues
	}

	envRev, _ := ParseCanonicalRevision(hdr.Revision)
	if keyValid && envRev != revKey {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "envelope_json",
			Message:    fmt.Sprintf("%s %s envelope revision %d does not match revision_key %q", receipt, formatRecordKey(parts), envRev, revKeyStr),
		})
	} else if revColErr == nil && envRev != revCol {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "envelope_json",
			Message:    fmt.Sprintf("%s %s envelope revision %d does not match revision column %d", receipt, formatRecordKey(parts), envRev, revCol),
		})
	}

	if !keyValid {
		return validatedRevision{}, issues
	}
	digest, _ := canonicalEnvelopeDigest(rawEnv)
	return validatedRevision{
		rev:           revKey,
		status:        hdr.Status,
		schemaVersion: hdr.SchemaVersion,
		envDigest:     digest,
		rawPayload:    trimmedPayload,
		valid:         true,
	}, issues
}

func validateC1RevisionKey(name, receipt string, parts []string, expectedParts int) []IntegrityIssue {
	if len(parts) != expectedParts {
		return nil
	}
	if parts[0] == "" {
		return []IntegrityIssue{{
			Code:       "invalid_key",
			Collection: receipt,
			Key:        parts,
			Message:    fmt.Sprintf("%s %s has empty key", receipt, formatRecordKey(parts)),
		}}
	}
	if name == "ownershipedgerev" {
		kind, _, err := parseCanonicalAssetRef(parts[0])
		if err != nil || !isCanonicalAssetKind(kind) {
			return []IntegrityIssue{{
				Code:       "invalid_key",
				Collection: receipt,
				Key:        parts,
				Message:    fmt.Sprintf("%s %s has invalid asset_ref key: must be canonical account|property|policy|grant|other:<encoded-id>", receipt, formatRecordKey(parts)),
			}}
		}
	}
	if (name == "householdmandaterev" || name == "closepolicyrev") && parts[0] != "default" {
		return []IntegrityIssue{{
			Code:       "invalid_key",
			Collection: receipt,
			Key:        parts,
			Message:    fmt.Sprintf("%s %s has non-singleton key %q: must be \"default\"", receipt, formatRecordKey(parts), parts[0]),
		}}
	}
	if (name == "changeproposalrev" || name == "decisionrecordrev") && !isValidC6RecordID(parts[0]) {
		return []IntegrityIssue{{
			Code:       "invalid_key",
			Collection: receipt,
			Key:        parts,
			Message:    fmt.Sprintf("%s %s has invalid id key %q", receipt, formatRecordKey(parts), parts[0]),
		}}
	}
	if name == "exceptionstaterev" && !isValidC6ExceptionFingerprint(parts[0]) {
		return []IntegrityIssue{{
			Code:       "invalid_key",
			Collection: receipt,
			Key:        parts,
			Message:    fmt.Sprintf("%s %s has invalid fingerprint key %q", receipt, formatRecordKey(parts), parts[0]),
		}}
	}
	if name == "monthlycloserev" && !isValidC7MonthKey(parts[0]) {
		return []IntegrityIssue{{
			Code:       "invalid_key",
			Collection: receipt,
			Key:        parts,
			Message:    fmt.Sprintf("%s %s has invalid YYYY-MM month key %q", receipt, formatRecordKey(parts), parts[0]),
		}}
	}
	if name == "datasourcerev" && !isValidA1DataSourceID(parts[0]) {
		return []IntegrityIssue{{
			Code:       "invalid_key",
			Collection: receipt,
			Key:        parts,
			Message:    fmt.Sprintf("%s %s has invalid data source id key %q", receipt, formatRecordKey(parts), parts[0]),
		}}
	}
	if name == "synccoveragerev" && !isValidA1SyncCoverageKey(parts[0]) {
		return []IntegrityIssue{{
			Code:       "invalid_key",
			Collection: receipt,
			Key:        parts,
			Message:    fmt.Sprintf("%s %s has invalid sync coverage composite key %q", receipt, formatRecordKey(parts), parts[0]),
		}}
	}
	if name == "sourcerecordrev" && !isValidA1SourceRecordKey(parts[0]) {
		return []IntegrityIssue{{
			Code:       "invalid_key",
			Collection: receipt,
			Key:        parts,
			Message:    fmt.Sprintf("%s %s has invalid source record composite key %q", receipt, formatRecordKey(parts), parts[0]),
		}}
	}
	if (name == "householdgoalrev" || name == "householdlifeeventrev" || name == "baselineplanrev") && !isValidC6RecordID(parts[0]) {
		return []IntegrityIssue{{
			Code:       "invalid_key",
			Collection: receipt,
			Key:        parts,
			Message:    fmt.Sprintf("%s %s has invalid id key %q", receipt, formatRecordKey(parts), parts[0]),
		}}
	}
	if name == "taxyearpositionrev" && !isValidTaxYearKey(parts[0]) {
		return []IntegrityIssue{{
			Code:       "invalid_key",
			Collection: receipt,
			Key:        parts,
			Message:    fmt.Sprintf("%s %s has invalid YYYY tax year key %q", receipt, formatRecordKey(parts), parts[0]),
		}}
	}
	if name == "privatebusinessk1rev" && !isValidTaxYearSlug(parts[0]) {
		return []IntegrityIssue{{
			Code:       "invalid_key",
			Collection: receipt,
			Key:        parts,
			Message:    fmt.Sprintf("%s %s has invalid id key %q", receipt, formatRecordKey(parts), parts[0]),
		}}
	}
	if (name == "evidencerefrev" || name == "extractionintakerev") && !isValidC11RecordID(parts[0]) {
		return []IntegrityIssue{{
			Code:       "invalid_key",
			Collection: receipt,
			Key:        parts,
			Message:    fmt.Sprintf("%s has invalid id key", receipt),
		}}
	}

	return nil
}

func validateC1CurrentRow(
	name string,
	receipt string,
	parts []string,
	fields map[string]json.RawMessage,
	expectedParts int,
	embeddedBad bool,
	activeEntities map[string]struct{},
) (c1CurrentState, []IntegrityIssue) {
	state := c1CurrentState{parts: parts}
	var issues []IntegrityIssue

	if len(parts) == expectedParts {
		if parts[0] == "" {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_key",
				Collection: receipt,
				Key:        parts,
				Message:    fmt.Sprintf("%s %s has empty key", receipt, formatRecordKey(parts)),
			})
		} else if name == "ownershipedge" {
			kind, _, err := parseCanonicalAssetRef(parts[0])
			if err != nil || !isCanonicalAssetKind(kind) {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_key",
					Collection: receipt,
					Key:        parts,
					Message:    fmt.Sprintf("%s %s has invalid asset_ref key: must be canonical account|property|policy|grant|other:<encoded-id>", receipt, formatRecordKey(parts)),
				})
			}
		} else if (name == "householdmandate" || name == "closepolicy") && parts[0] != "default" {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_key",
				Collection: receipt,
				Key:        parts,
				Message:    fmt.Sprintf("%s %s has non-singleton key %q: must be \"default\"", receipt, formatRecordKey(parts), parts[0]),
			})
		} else if (name == "changeproposal" || name == "decisionrecord") && !isValidC6RecordID(parts[0]) {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_key",
				Collection: receipt,
				Key:        parts,
				Message:    fmt.Sprintf("%s %s has invalid id key %q", receipt, formatRecordKey(parts), parts[0]),
			})
		} else if name == "exceptionstate" && !isValidC6ExceptionFingerprint(parts[0]) {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_key",
				Collection: receipt,
				Key:        parts,
				Message:    fmt.Sprintf("%s %s has invalid fingerprint key %q", receipt, formatRecordKey(parts), parts[0]),
			})
		} else if name == "monthlyclose" && !isValidC7MonthKey(parts[0]) {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_key",
				Collection: receipt,
				Key:        parts,
				Message:    fmt.Sprintf("%s %s has invalid YYYY-MM month key %q", receipt, formatRecordKey(parts), parts[0]),
			})
		} else if name == "datasource" && !isValidA1DataSourceID(parts[0]) {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_key",
				Collection: receipt,
				Key:        parts,
				Message:    fmt.Sprintf("%s %s has invalid data source id key %q", receipt, formatRecordKey(parts), parts[0]),
			})
		} else if name == "synccoverage" && !isValidA1SyncCoverageKey(parts[0]) {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_key",
				Collection: receipt,
				Key:        parts,
				Message:    fmt.Sprintf("%s %s has invalid sync coverage composite key %q", receipt, formatRecordKey(parts), parts[0]),
			})
		} else if name == "sourcerecord" && !isValidA1SourceRecordKey(parts[0]) {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_key",
				Collection: receipt,
				Key:        parts,
				Message:    fmt.Sprintf("%s %s has invalid source record composite key %q", receipt, formatRecordKey(parts), parts[0]),
			})
		} else if (name == "householdgoal" || name == "householdlifeevent" || name == "baselineplan") && !isValidC6RecordID(parts[0]) {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_key",
				Collection: receipt,
				Key:        parts,
				Message:    fmt.Sprintf("%s %s has invalid id key %q", receipt, formatRecordKey(parts), parts[0]),
			})
		} else if name == "taxyearposition" && !isValidTaxYearKey(parts[0]) {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_key",
				Collection: receipt,
				Key:        parts,
				Message:    fmt.Sprintf("%s %s has invalid YYYY tax year key %q", receipt, formatRecordKey(parts), parts[0]),
			})
		} else if name == "privatebusinessk1" && !isValidTaxYearSlug(parts[0]) {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_key",
				Collection: receipt,
				Key:        parts,
				Message:    fmt.Sprintf("%s %s has invalid id key %q", receipt, formatRecordKey(parts), parts[0]),
			})
		} else if (name == "evidenceref" || name == "extractionintake") && !isValidC11RecordID(parts[0]) {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_key",
				Collection: receipt,
				Key:        parts,
				Message:    fmt.Sprintf("%s has invalid id key", receipt),
			})
		}
	}

	if fields == nil {
		return state, issues
	}

	revCol, revColErr := parseExactPositiveInt64(fields["revision"])
	if revColErr != nil {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "revision",
			Message:    fmt.Sprintf("invalid %s.revision at %s: %v", receipt, formatRecordKey(parts), revColErr),
		})
	} else {
		state.rev = revCol
		state.hasRev = true
	}

	if embeddedBad {
		return state, issues
	}

	var envStr string
	if err := json.Unmarshal(bytes.TrimSpace(fields["envelope_json"]), &envStr); err != nil {
		return state, issues
	}
	rawEnv := []byte(envStr)
	if !utf8.Valid(rawEnv) {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "envelope_json",
			Message:    fmt.Sprintf("invalid %s.envelope_json at %s: must be valid UTF-8", receipt, formatRecordKey(parts)),
		})
		return state, issues
	}

	hdr, rawPayload, hasPayload, hasSchemaVersion, err := decodeRawEnvelope(rawEnv)
	if err != nil {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "envelope_json",
			Message:    envelopeErrorMessage(receipt, parts, err),
		})
		return state, issues
	}
	if !hasSchemaVersion || hdr.SchemaVersion < 1 {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "envelope_json",
			Message:    fmt.Sprintf("invalid %s.envelope_json at %s: schemaVersion must be >= 1", receipt, formatRecordKey(parts)),
		})
		return state, issues
	}
	state.schemaVersion = hdr.SchemaVersion
	if (name == "insurancepolicy" || name == "householdmandate" || name == "changeproposal" || name == "decisionrecord" || name == "exceptionstate" || name == "monthlyclose" || name == "datasource" || name == "synccoverage" || name == "sourcerecord" || name == "householdgoal" || name == "householdlifeevent" || name == "baselineplan" || name == "taxyearposition" || name == "privatebusinessk1" || name == "evidenceref" || name == "extractionintake" || name == "standingauthorization" || name == "standingauthusage" || name == "closepolicy") && hdr.SchemaVersion > 1 {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "envelope_json",
			Message:    fmt.Sprintf("invalid %s.envelope_json at %s: unsupported schemaVersion %d (max supported 1)", receipt, formatRecordKey(parts), hdr.SchemaVersion),
		})
	}
	if err := validateEnvelopeFields(
		hdr.Revision,
		hdr.Status,
		hdr.EffectiveAt,
		hdr.RecordedAt,
		hdr.ActorEntityID,
		hdr.SourceDocID,
		hdr.ProposalID,
	); err != nil {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "envelope_json",
			Message:    envelopeErrorMessage(receipt, parts, err),
		})
		return state, issues
	}

	if hdr.Status != EnvelopeStatusActive {
		issues = append(issues, IntegrityIssue{
			Code:       "tombstone_current_mismatch",
			Collection: receipt,
			Key:        parts,
			Field:      "envelope_json",
			Message:    fmt.Sprintf("%s %s current row has non-active status %q", receipt, formatRecordKey(parts), hdr.Status),
		})
		return state, issues
	}
	state.isActive = true

	trimmedPayload := bytes.TrimSpace(rawPayload)
	if !hasPayload || len(trimmedPayload) == 0 || bytes.Equal(trimmedPayload, []byte("null")) || !utf8.Valid(trimmedPayload) || !json.Valid(trimmedPayload) {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "envelope_json",
			Message:    fmt.Sprintf("invalid %s.envelope_json at %s: active envelope requires non-null valid JSON payload", receipt, formatRecordKey(parts)),
		})
		return state, issues
	}

	envRev, _ := ParseCanonicalRevision(hdr.Revision)
	if revColErr == nil && envRev != revCol {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "envelope_json",
			Message:    fmt.Sprintf("%s %s envelope revision %d does not match revision column %d", receipt, formatRecordKey(parts), envRev, revCol),
		})
	}
	if name == "standingauthusage" && envRev != 1 {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "envelope_json",
			Message:    "usage receipt must be an active revision 1",
		})
	}

	if digest, ok := canonicalEnvelopeDigest(rawEnv); ok {
		state.envDigest = digest
		state.hasDigest = true
	}

	if hdr.SchemaVersion == 1 && len(parts) == expectedParts {
		switch name {
		case "householdentity":
			issues = append(issues, validateHouseholdEntityPayload(receipt, parts, trimmedPayload)...)
		case "estateinstrument":
			issues = append(issues, validateEstateInstrumentPayload(receipt, parts, trimmedPayload, activeEntities)...)
		case "ownershipedge":
			issues = append(issues, validateOwnershipEdgePayload(receipt, parts, parts[0], trimmedPayload, activeEntities)...)
		case "documentref":
			issues = append(issues, validateDocumentRefPayload(receipt, parts, trimmedPayload)...)
		case "advisorcontact":
			issues = append(issues, validateAdvisorContactPayload(receipt, parts, trimmedPayload)...)
		case "otherasset":
			issues = append(issues, validateOtherAssetPayload(receipt, parts, trimmedPayload)...)
		case "insurancepolicy":
			issues = append(issues, validateInsurancePolicyPayload(receipt, parts, trimmedPayload)...)
		case "householdmandate":
			issues = append(issues, validateHouseholdMandatePayload(receipt, parts, trimmedPayload)...)
		case "changeproposal":
			issues = append(issues, validateChangeProposalPayload(receipt, parts, trimmedPayload)...)
		case "decisionrecord":
			issues = append(issues, validateDecisionRecordPayload(receipt, parts, trimmedPayload)...)
		case "exceptionstate":
			issues = append(issues, validateExceptionStatePayload(receipt, parts, trimmedPayload)...)
		case "monthlyclose":
			issues = append(issues, validateMonthlyClosePayload(receipt, parts, envRev, trimmedPayload)...)
		case "datasource":
			issues = append(issues, validateDataSourcePayload(receipt, parts, trimmedPayload)...)
		case "synccoverage":
			issues = append(issues, validateSyncCoveragePayload(receipt, parts, trimmedPayload)...)
		case "sourcerecord":
			issues = append(issues, validateSourceRecordPayload(receipt, parts, trimmedPayload)...)
		case "householdgoal":
			issues = append(issues, validateHouseholdGoalPayload(receipt, parts, trimmedPayload)...)
		case "householdlifeevent":
			issues = append(issues, validateHouseholdLifeEventPayload(receipt, parts, trimmedPayload)...)
		case "baselineplan":
			issues = append(issues, validateBaselinePlanPayload(receipt, parts, trimmedPayload)...)
		case "taxyearposition":
			issues = append(issues, validateTaxYearPositionPayload(receipt, parts, trimmedPayload)...)
		case "privatebusinessk1":
			issues = append(issues, validatePrivateBusinessK1Payload(receipt, parts, trimmedPayload)...)
		case "evidenceref":
			issues = append(issues, validateEvidenceRefPayload(receipt, parts, trimmedPayload)...)
		case "extractionintake":
			issues = append(issues, validateExtractionIntakePayload(receipt, parts, trimmedPayload)...)
		case "standingauthorization":
			issues = append(issues, validateStandingAuthorizationPayload(receipt, parts, trimmedPayload)...)
		case "standingauthusage":
			issues = append(issues, validateStandingAuthUsagePayload(receipt, parts, trimmedPayload)...)
		case "closepolicy":
			issues = append(issues, validateClosePolicyPayload(receipt, parts, trimmedPayload)...)
		}
	}
	return state, issues
}

func checkStrictCurrentHistory(
	receipt string,
	revSpec revisionCollectionSpec,
	currentByEntity map[string]c1CurrentState,
	latestByEntity map[string]latestRevisionState,
	revisionsByEntity map[string]map[int64]c1RevisionEntry,
) []IntegrityIssue {
	var issues []IntegrityIssue

	latestKeys := make([]string, 0, len(latestByEntity))
	for k := range latestByEntity {
		latestKeys = append(latestKeys, k)
	}
	sort.Strings(latestKeys)
	for _, eKey := range latestKeys {
		state := latestByEntity[eKey]
		cur, existsInCurrent := currentByEntity[eKey]
		targetKey := formatTargetKey(state.entityParts)
		switch state.status {
		case EnvelopeStatusActive:
			if !existsInCurrent {
				issues = append(issues, orphanIssue(receipt, state.parts, "", revSpec.parentReceipt, targetKey))
			} else if cur.hasRev && cur.rev != state.rev {
				if _, hasCurRev := revisionsByEntity[eKey][cur.rev]; hasCurRev {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_key",
						Collection: revSpec.parentReceipt,
						Key:        cur.parts,
						Field:      "revision",
						Target:     receipt,
						TargetKey:  formatTargetKey(state.parts),
						Message:    fmt.Sprintf("%s %s current revision %d diverges from latest %s revision %d", revSpec.parentReceipt, formatRecordKey(cur.parts), cur.rev, receipt, state.rev),
					})
				}
			}
		case EnvelopeStatusTombstoned:
			if existsInCurrent {
				issues = append(issues, tombstoneCurrentMismatchIssue(receipt, state.parts, revSpec.parentReceipt, targetKey))
			}
		}
	}

	currentKeys := make([]string, 0, len(currentByEntity))
	for k := range currentByEntity {
		currentKeys = append(currentKeys, k)
	}
	sort.Strings(currentKeys)
	for _, eKey := range currentKeys {
		cur := currentByEntity[eKey]
		if !cur.hasRev {
			continue
		}
		entry, ok := revisionsByEntity[eKey][cur.rev]
		if !ok {
			wantParts := append(slices.Clone(cur.parts), FormatRevisionKey(cur.rev))
			issues = append(issues, orphanIssue(revSpec.parentReceipt, cur.parts, "revision", receipt, formatTargetKey(wantParts)))
			continue
		}
		if entry.status == EnvelopeStatusTombstoned {
			if latest, okLatest := latestByEntity[eKey]; !okLatest || latest.status != EnvelopeStatusTombstoned {
				issues = append(issues, tombstoneCurrentMismatchIssue(revSpec.parentReceipt, cur.parts, receipt, formatTargetKey(entry.parts)))
			}
			continue
		}
		if cur.hasDigest && entry.envDigest != cur.envDigest {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: revSpec.parentReceipt,
				Key:        cur.parts,
				Field:      "envelope_json",
				Target:     receipt,
				TargetKey:  formatTargetKey(entry.parts),
				Message:    fmt.Sprintf("%s %s envelope_json diverges from %s %s", revSpec.parentReceipt, formatRecordKey(cur.parts), receipt, formatTargetKey(entry.parts)),
			})
		}
	}

	return issues
}

func isCanonicalAssetRefUnreserved(b byte) bool {
	return ('A' <= b && b <= 'Z') ||
		('a' <= b && b <= 'z') ||
		('0' <= b && b <= '9') ||
		b == '-' || b == '.' || b == '_' || b == '~'
}

func fromCanonicalUpperHex(b byte) (byte, bool) {
	switch {
	case '0' <= b && b <= '9':
		return b - '0', true
	case 'A' <= b && b <= 'F':
		return b - 'A' + 10, true
	default:
		return 0, false
	}
}

func isCanonicalAssetKind(kind string) bool {
	switch kind {
	case "account", "property", "policy", "grant", "other":
		return true
	default:
		return false
	}
}

func parseCanonicalAssetRef(raw string) (string, string, error) {
	if !utf8.ValidString(raw) {
		return "", "", errors.New("reference must be valid UTF-8")
	}
	prefix, encoded, ok := strings.Cut(raw, ":")
	if !ok {
		return "", "", errors.New("reference must have format <kind>:<encoded-id>")
	}
	switch prefix {
	case "account", "property", "policy", "grant", "other", "entity", "doc":
	default:
		return "", "", fmt.Errorf("unknown reference prefix %q", prefix)
	}
	if encoded == "" {
		return "", "", errors.New("reference ID must be nonempty")
	}
	decoded := make([]byte, 0, len(encoded))
	for i := 0; i < len(encoded); i++ {
		c := encoded[i]
		switch {
		case c == ':':
			return "", "", errors.New("reference must not contain extra raw colons")
		case isCanonicalAssetRefUnreserved(c):
			decoded = append(decoded, c)
		case c == '%':
			if i+2 >= len(encoded) {
				return "", "", errors.New("reference has truncated percent-encoding")
			}
			hi, okHi := fromCanonicalUpperHex(encoded[i+1])
			lo, okLo := fromCanonicalUpperHex(encoded[i+2])
			if !okHi || !okLo {
				return "", "", errors.New("reference percent-encoding must use uppercase hex")
			}
			val := (hi << 4) | lo
			if isCanonicalAssetRefUnreserved(val) {
				return "", "", errors.New("reference must not percent-encode unreserved bytes")
			}
			decoded = append(decoded, val)
			i += 2
		default:
			return "", "", fmt.Errorf("reference contains unencoded byte 0x%02X", c)
		}
	}
	if !utf8.Valid(decoded) {
		return "", "", errors.New("decoded reference ID must be valid UTF-8")
	}
	id := string(decoded)
	if id == "" || strings.TrimSpace(id) != id || strings.IndexFunc(id, unicode.IsControl) >= 0 {
		return "", "", errors.New("invalid decoded reference ID")
	}
	return prefix, id, nil
}

func checkC1EntityRef(receipt string, parts []string, field, rawRef string, activeEntities map[string]struct{}) (string, *IntegrityIssue) {
	kind, id, err := parseCanonicalAssetRef(rawRef)
	if err != nil || kind != "entity" {
		issue := IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      field,
			Message:    fmt.Sprintf("invalid %s.%s entity reference %q at %s", receipt, field, rawRef, formatRecordKey(parts)),
		}
		return "", &issue
	}
	if activeEntities != nil {
		if _, ok := activeEntities[id]; !ok {
			issue := orphanIssue(receipt, parts, field, "household_entity", id)
			return id, &issue
		}
	}
	return id, nil
}

func validateHouseholdEntityPayload(receipt string, parts []string, rawPayload []byte) []IntegrityIssue {
	var payload struct {
		ID          string `json:"id"`
		Kind        string `json:"kind"`
		DisplayName string `json:"displayName"`
	}
	if err := json.Unmarshal(rawPayload, &payload); err != nil {
		return []IntegrityIssue{{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "envelope_json",
			Message:    fmt.Sprintf("invalid %s payload at %s: %v", receipt, formatRecordKey(parts), err),
		}}
	}
	var issues []IntegrityIssue
	if payload.ID != parts[0] {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "id",
			Message:    fmt.Sprintf("%s %s payload id %q does not match key %q", receipt, formatRecordKey(parts), payload.ID, parts[0]),
		})
	}
	switch payload.Kind {
	case "person", "trust", "llc", "estate":
	default:
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "kind",
			Message:    fmt.Sprintf("%s %s has invalid entity kind %q", receipt, formatRecordKey(parts), payload.Kind),
		})
	}
	if strings.TrimSpace(payload.DisplayName) == "" {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "displayName",
			Message:    fmt.Sprintf("%s %s has empty displayName", receipt, formatRecordKey(parts)),
		})
	}
	return issues
}

func validateEstateInstrumentPayload(receipt string, parts []string, rawPayload []byte, activeEntities map[string]struct{}) []IntegrityIssue {
	var payload struct {
		ID           string   `json:"id"`
		Kind         string   `json:"kind"`
		SubjectRefs  []string `json:"subjectRefs"`
		Appointments []struct {
			EntityRef string `json:"entityRef"`
			WardRef   string `json:"wardRef"`
		} `json:"appointments"`
	}
	if err := json.Unmarshal(rawPayload, &payload); err != nil {
		return []IntegrityIssue{{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "envelope_json",
			Message:    fmt.Sprintf("invalid %s payload at %s: %v", receipt, formatRecordKey(parts), err),
		}}
	}
	var issues []IntegrityIssue
	if payload.ID != parts[0] {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "id",
			Message:    fmt.Sprintf("%s %s payload id %q does not match key %q", receipt, formatRecordKey(parts), payload.ID, parts[0]),
		})
	}
	switch payload.Kind {
	case "revocable_trust", "irrevocable_trust", "will", "fin_poa", "med_poa":
	default:
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "kind",
			Message:    fmt.Sprintf("%s %s has invalid estate instrument kind %q", receipt, formatRecordKey(parts), payload.Kind),
		})
	}
	for i, ref := range payload.SubjectRefs {
		if _, issue := checkC1EntityRef(receipt, parts, fmt.Sprintf("subjectRefs[%d]", i), ref, activeEntities); issue != nil {
			issues = append(issues, *issue)
		}
	}
	for i, appt := range payload.Appointments {
		if _, issue := checkC1EntityRef(receipt, parts, fmt.Sprintf("appointments[%d].entityRef", i), appt.EntityRef, activeEntities); issue != nil {
			issues = append(issues, *issue)
		}
		if appt.WardRef != "" {
			if _, issue := checkC1EntityRef(receipt, parts, fmt.Sprintf("appointments[%d].wardRef", i), appt.WardRef, activeEntities); issue != nil {
				issues = append(issues, *issue)
			}
		}
	}
	return issues
}

type rawOwnershipShare struct {
	EntityRef string          `json:"entityRef"`
	Bps       json.RawMessage `json:"bps"`
}

func parseExactShareBps(raw json.RawMessage) (int64, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] < '1' || trimmed[0] > '9' {
		return 0, errors.New("bps must be a positive integer between 1 and 10000")
	}
	for i := 1; i < len(trimmed); i++ {
		if trimmed[i] < '0' || trimmed[i] > '9' {
			return 0, errors.New("bps must be an exact integer between 1 and 10000")
		}
	}
	n, err := strconv.ParseInt(string(trimmed), 10, 64)
	if err != nil || n < 1 || n > 10000 {
		return 0, errors.New("bps must be an integer between 1 and 10000")
	}
	return n, nil
}

func validateC1ShareGroup(receipt string, parts []string, field string, shares []rawOwnershipShare, required bool, activeEntities map[string]struct{}) []IntegrityIssue {
	if len(shares) == 0 {
		if required {
			return []IntegrityIssue{{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      field,
				Message:    fmt.Sprintf("%s %s field %s must be nonempty", receipt, formatRecordKey(parts), field),
			}}
		}
		return nil
	}
	var issues []IntegrityIssue
	seen := make(map[string]struct{}, len(shares))
	var total int64
	allBpsValid := true
	for i, share := range shares {
		entityField := fmt.Sprintf("%s[%d].entityRef", field, i)
		bpsField := fmt.Sprintf("%s[%d].bps", field, i)
		id, issue := checkC1EntityRef(receipt, parts, entityField, share.EntityRef, activeEntities)
		if issue != nil {
			issues = append(issues, *issue)
		}
		if id != "" {
			if _, dup := seen[id]; dup {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      entityField,
					Message:    fmt.Sprintf("%s %s field %s has duplicate entity reference %q", receipt, formatRecordKey(parts), entityField, share.EntityRef),
				})
			} else {
				seen[id] = struct{}{}
			}
		}
		bps, err := parseExactShareBps(share.Bps)
		if err != nil {
			allBpsValid = false
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      bpsField,
				Message:    fmt.Sprintf("%s %s field %s has corrupt basis-point share: %v", receipt, formatRecordKey(parts), bpsField, err),
			})
			continue
		}
		if total > math.MaxInt64-bps {
			allBpsValid = false
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      field,
				Message:    fmt.Sprintf("%s %s field %s basis-point share sum overflows integer bounds", receipt, formatRecordKey(parts), field),
			})
			continue
		}
		total += bps
	}
	if allBpsValid && total != 10000 {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      field,
			Message:    fmt.Sprintf("%s %s field %s basis-point shares must sum to exactly 10000, got %d", receipt, formatRecordKey(parts), field, total),
		})
	}
	return issues
}

func validateOwnershipEdgePayload(receipt string, parts []string, expectedAssetRef string, rawPayload []byte, activeEntities map[string]struct{}) []IntegrityIssue {
	var payload struct {
		AssetRef       string `json:"assetRef"`
		CurrentTitling struct {
			HolderRefs   []string `json:"holderRefs"`
			CustodianRef string   `json:"custodianRef"`
		} `json:"currentTitling"`
		TargetTitling struct {
			HolderRefs   []string `json:"holderRefs"`
			CustodianRef string   `json:"custodianRef"`
		} `json:"targetTitling"`
		Owners        []rawOwnershipShare `json:"owners"`
		Beneficiaries *struct {
			Applicability string              `json:"applicability"`
			Primary       []rawOwnershipShare `json:"primary"`
			Contingent    []rawOwnershipShare `json:"contingent"`
		} `json:"beneficiaries"`
	}
	if err := json.Unmarshal(rawPayload, &payload); err != nil {
		return []IntegrityIssue{{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "envelope_json",
			Message:    fmt.Sprintf("invalid %s payload at %s: %v", receipt, formatRecordKey(parts), err),
		}}
	}
	var issues []IntegrityIssue
	if payload.AssetRef != expectedAssetRef {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "assetRef",
			Message:    fmt.Sprintf("%s %s payload assetRef %q does not match key %q", receipt, formatRecordKey(parts), payload.AssetRef, expectedAssetRef),
		})
	}
	for i, ref := range payload.CurrentTitling.HolderRefs {
		if _, issue := checkC1EntityRef(receipt, parts, fmt.Sprintf("currentTitling.holderRefs[%d]", i), ref, activeEntities); issue != nil {
			issues = append(issues, *issue)
		}
	}
	if payload.CurrentTitling.CustodianRef != "" {
		if _, issue := checkC1EntityRef(receipt, parts, "currentTitling.custodianRef", payload.CurrentTitling.CustodianRef, activeEntities); issue != nil {
			issues = append(issues, *issue)
		}
	}
	for i, ref := range payload.TargetTitling.HolderRefs {
		if _, issue := checkC1EntityRef(receipt, parts, fmt.Sprintf("targetTitling.holderRefs[%d]", i), ref, activeEntities); issue != nil {
			issues = append(issues, *issue)
		}
	}
	if payload.TargetTitling.CustodianRef != "" {
		if _, issue := checkC1EntityRef(receipt, parts, "targetTitling.custodianRef", payload.TargetTitling.CustodianRef, activeEntities); issue != nil {
			issues = append(issues, *issue)
		}
	}
	issues = append(issues, validateC1ShareGroup(receipt, parts, "owners", payload.Owners, true, activeEntities)...)
	if payload.Beneficiaries != nil {
		switch payload.Beneficiaries.Applicability {
		case "designated":
			issues = append(issues, validateC1ShareGroup(receipt, parts, "beneficiaries.primary", payload.Beneficiaries.Primary, false, activeEntities)...)
			issues = append(issues, validateC1ShareGroup(receipt, parts, "beneficiaries.contingent", payload.Beneficiaries.Contingent, false, activeEntities)...)
		case "", "unknown", "not_applicable":
			if len(payload.Beneficiaries.Primary) > 0 {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      "beneficiaries.primary",
					Message:    fmt.Sprintf("%s %s field beneficiaries.primary must be empty when applicability is %q", receipt, formatRecordKey(parts), payload.Beneficiaries.Applicability),
				})
			}
			if len(payload.Beneficiaries.Contingent) > 0 {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      "beneficiaries.contingent",
					Message:    fmt.Sprintf("%s %s field beneficiaries.contingent must be empty when applicability is %q", receipt, formatRecordKey(parts), payload.Beneficiaries.Applicability),
				})
			}
		default:
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "beneficiaries.applicability",
				Message:    fmt.Sprintf("%s %s has invalid beneficiaries.applicability %q", receipt, formatRecordKey(parts), payload.Beneficiaries.Applicability),
			})
		}
	}
	return issues
}

func isLowerHex64(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		b := s[i]
		if !((b >= '0' && b <= '9') || (b >= 'a' && b <= 'f')) {
			return false
		}
	}
	return true
}

func fromAnyHexByte(b byte) (byte, bool) {
	switch {
	case '0' <= b && b <= '9':
		return b - '0', true
	case 'a' <= b && b <= 'f':
		return b - 'a' + 10, true
	case 'A' <= b && b <= 'F':
		return b - 'A' + 10, true
	default:
		return 0, false
	}
}

func isStoredLocalFileURI(raw string) bool {
	if !utf8.ValidString(raw) || len(raw) == 0 || len(raw) > 2048 || !strings.HasPrefix(raw, "file:///") {
		return false
	}
	if strings.TrimSpace(raw) != raw {
		return false
	}
	for _, r := range raw {
		if r == 0 || unicode.IsControl(r) || unicode.IsSpace(r) || r == '?' || r == '#' || r == '\\' {
			return false
		}
	}
	rest := raw[len("file:///"):]
	if rest == "" || strings.HasPrefix(rest, "/") {
		return false
	}
	segments := strings.Split(rest, "/")
	for i, seg := range segments {
		if seg == "" {
			return false
		}
		buf := make([]byte, 0, len(seg))
		for j := 0; j < len(seg); j++ {
			if seg[j] != '%' {
				buf = append(buf, seg[j])
				continue
			}
			if j+2 >= len(seg) {
				return false
			}
			hi, okHi := fromAnyHexByte(seg[j+1])
			lo, okLo := fromAnyHexByte(seg[j+2])
			if !okHi || !okLo {
				return false
			}
			buf = append(buf, (hi<<4)|lo)
			j += 2
		}
		if !utf8.Valid(buf) {
			return false
		}
		decoded := string(buf)
		for _, r := range decoded {
			if r == 0 || unicode.IsControl(r) || r == '\\' || r == '/' {
				return false
			}
		}
		if decoded == "." || decoded == ".." {
			return false
		}
		if i == 0 && len(segments) == 1 && len(decoded) == 2 &&
			(('A' <= decoded[0] && decoded[0] <= 'Z') || ('a' <= decoded[0] && decoded[0] <= 'z')) &&
			decoded[1] == ':' {
			return false
		}
	}
	return true
}

func validateC2LinkedRefs(receipt string, parts []string, refs []string) []IntegrityIssue {
	var issues []IntegrityIssue
	if len(refs) > 100 {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "linkedRefs",
			Message:    fmt.Sprintf("%s %s linkedRefs exceeds maximum of 100 links", receipt, formatRecordKey(parts)),
		})
	}
	seen := make(map[string]struct{}, len(refs))
	for i, ref := range refs {
		field := fmt.Sprintf("linkedRefs[%d]", i)
		if _, _, err := parseCanonicalAssetRef(ref); err != nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      field,
				Message:    fmt.Sprintf("invalid %s.%s reference %q at %s: %v", receipt, field, ref, formatRecordKey(parts), err),
			})
			continue
		}
		if _, dup := seen[ref]; dup {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      field,
				Message:    fmt.Sprintf("%s %s field %s has duplicate reference %q", receipt, formatRecordKey(parts), field, ref),
			})
			continue
		}
		seen[ref] = struct{}{}
	}
	return issues
}

func validateDocumentRefPayload(receipt string, parts []string, rawPayload []byte) []IntegrityIssue {
	var rawFields map[string]json.RawMessage
	_ = json.Unmarshal(rawPayload, &rawFields)
	var payload struct {
		ID            string   `json:"id"`
		Kind          string   `json:"kind"`
		Title         string   `json:"title"`
		URI           string   `json:"uri"`
		SHA256        string   `json:"sha256"`
		EffectiveDate string   `json:"effectiveDate"`
		ExpiresOn     string   `json:"expiresOn"`
		VerifiedAt    string   `json:"verifiedAt"`
		TaxYear       int      `json:"taxYear"`
		POAType       string   `json:"poaType"`
		LinkedRefs    []string `json:"linkedRefs"`
	}
	if err := json.Unmarshal(rawPayload, &payload); err != nil {
		return []IntegrityIssue{{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "envelope_json",
			Message:    fmt.Sprintf("invalid %s payload at %s: %v", receipt, formatRecordKey(parts), err),
		}}
	}
	var issues []IntegrityIssue
	if payload.ID != parts[0] {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "id",
			Message:    fmt.Sprintf("%s %s payload id %q does not match key %q", receipt, formatRecordKey(parts), payload.ID, parts[0]),
		})
	}
	switch payload.Kind {
	case "trust", "will", "poa", "deed", "policy_dec", "1040", "w2", "paystub", "statement", "capital_improvement", "k1", "1099", "estimated_tax_receipt":
	default:
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "kind",
			Message:    fmt.Sprintf("%s %s has invalid document kind %q", receipt, formatRecordKey(parts), payload.Kind),
		})
	}
	if strings.TrimSpace(payload.Title) == "" {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "title",
			Message:    fmt.Sprintf("%s %s has empty title", receipt, formatRecordKey(parts)),
		})
	}
	if !isStoredLocalFileURI(payload.URI) {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "uri",
			Message:    fmt.Sprintf("%s %s has invalid local document uri", receipt, formatRecordKey(parts)),
		})
	}
	if !isLowerHex64(payload.SHA256) {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "sha256",
			Message:    fmt.Sprintf("%s %s has invalid sha256 digest", receipt, formatRecordKey(parts)),
		})
	}
	effErr := ValidateEffectiveAt(payload.EffectiveDate)
	if effErr != nil {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "effectiveDate",
			Message:    fmt.Sprintf("%s %s has invalid effectiveDate: %v", receipt, formatRecordKey(parts), effErr),
		})
	}
	if payload.ExpiresOn != "" {
		if err := ValidateEffectiveAt(payload.ExpiresOn); err != nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "expiresOn",
				Message:    fmt.Sprintf("%s %s has invalid expiresOn: %v", receipt, formatRecordKey(parts), err),
			})
		} else if effErr == nil && payload.ExpiresOn < payload.EffectiveDate {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "expiresOn",
				Message:    fmt.Sprintf("%s %s expiresOn %q precedes effectiveDate %q", receipt, formatRecordKey(parts), payload.ExpiresOn, payload.EffectiveDate),
			})
		}
	}
	if payload.VerifiedAt != "" {
		if !strings.HasSuffix(payload.VerifiedAt, "Z") {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "verifiedAt",
				Message:    fmt.Sprintf("%s %s verifiedAt %q must be a UTC RFC3339 instant ending in 'Z'", receipt, formatRecordKey(parts), payload.VerifiedAt),
			})
		} else if _, err := ValidateRecordedAt(payload.VerifiedAt); err != nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "verifiedAt",
				Message:    fmt.Sprintf("%s %s has invalid verifiedAt: %v", receipt, formatRecordKey(parts), err),
			})
		}
	}
	rawTaxYear, hasTaxYear := rawFields["taxYear"]
	switch payload.Kind {
	case "1040", "k1", "1099", "estimated_tax_receipt":
		ty, okInt := parseStoredExactInt(rawTaxYear)
		if !hasTaxYear || !okInt || ty < 1000 || ty > 9999 {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "taxYear",
				Message:    fmt.Sprintf("%s %s %s document requires 4-digit taxYear", receipt, formatRecordKey(parts), payload.Kind),
			})
		}
	case "w2", "paystub", "statement", "capital_improvement":
		if hasTaxYear {
			ty, okInt := parseStoredExactInt(rawTaxYear)
			if !okInt || ty < 1000 || ty > 9999 {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      "taxYear",
					Message:    fmt.Sprintf("%s %s %s document taxYear must be a 4-digit integer between 1000 and 9999 when supplied", receipt, formatRecordKey(parts), payload.Kind),
				})
			}
		}
	case "trust", "will", "poa", "deed", "policy_dec":
		if hasTaxYear {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "taxYear",
				Message:    fmt.Sprintf("%s %s taxYear is not allowed for %s documents", receipt, formatRecordKey(parts), payload.Kind),
			})
		}
	}
	if payload.Kind == "poa" {
		if payload.POAType != "financial" && payload.POAType != "medical" {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "poaType",
				Message:    fmt.Sprintf("%s %s poa document requires financial or medical poaType", receipt, formatRecordKey(parts)),
			})
		}
	} else if payload.POAType != "" {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "poaType",
			Message:    fmt.Sprintf("%s %s poaType is only allowed for poa documents", receipt, formatRecordKey(parts)),
		})
	}
	issues = append(issues, validateC2LinkedRefs(receipt, parts, payload.LinkedRefs)...)
	return issues
}

func validateAdvisorContactPayload(receipt string, parts []string, rawPayload []byte) []IntegrityIssue {
	var payload struct {
		ID         string   `json:"id"`
		Role       string   `json:"role"`
		Name       string   `json:"name"`
		LinkedRefs []string `json:"linkedRefs"`
	}
	if err := json.Unmarshal(rawPayload, &payload); err != nil {
		return []IntegrityIssue{{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "envelope_json",
			Message:    fmt.Sprintf("invalid %s payload at %s: %v", receipt, formatRecordKey(parts), err),
		}}
	}
	var issues []IntegrityIssue
	if payload.ID != parts[0] {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "id",
			Message:    fmt.Sprintf("%s %s payload id %q does not match key %q", receipt, formatRecordKey(parts), payload.ID, parts[0]),
		})
	}
	switch payload.Role {
	case "cpa", "estate_attorney", "insurance", "advisor", "hr":
	default:
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "role",
			Message:    fmt.Sprintf("%s %s has invalid advisor role %q", receipt, formatRecordKey(parts), payload.Role),
		})
	}
	if strings.TrimSpace(payload.Name) == "" {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "name",
			Message:    fmt.Sprintf("%s %s has empty name", receipt, formatRecordKey(parts)),
		})
	}
	issues = append(issues, validateC2LinkedRefs(receipt, parts, payload.LinkedRefs)...)
	return issues
}

func isOtherAssetSlug(id string) bool {
	if len(id) == 0 || len(id) > 64 {
		return false
	}
	b0 := id[0]
	if !((b0 >= 'a' && b0 <= 'z') || (b0 >= '0' && b0 <= '9')) {
		return false
	}
	for i := 1; i < len(id); i++ {
		b := id[i]
		if !((b >= 'a' && b <= 'z') || (b >= '0' && b <= '9') || b == '.' || b == '_' || b == '-') {
			return false
		}
	}
	return true
}

func parseStoredNonNegativeUSD(raw json.RawMessage, maxAmountCents int64) (int64, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
		return 0, errors.New("USD amount must be a JSON object")
	}
	if len(fields) != 2 {
		return 0, errors.New("USD amount must contain exactly currency and amount")
	}
	var currency, amount string
	if err := json.Unmarshal(fields["currency"], &currency); err != nil || currency != "USD" {
		return 0, errors.New("expected currency USD")
	}
	if err := json.Unmarshal(fields["amount"], &amount); err != nil || amount == "" {
		return 0, errors.New("USD amount must be a decimal string")
	}
	if strings.HasPrefix(amount, "-") {
		return 0, errors.New("USD amount must be non-negative")
	}
	whole, frac, hasDot := strings.Cut(amount, ".")
	if whole == "" || (len(whole) > 1 && whole[0] == '0') {
		return 0, errors.New("USD amount must be a canonical non-negative decimal")
	}
	for i := 0; i < len(whole); i++ {
		if whole[i] < '0' || whole[i] > '9' {
			return 0, errors.New("USD amount must contain only digits")
		}
	}
	if hasDot {
		if len(frac) < 1 || len(frac) > 2 {
			return 0, errors.New("USD amount must have at most two fractional digits")
		}
		for i := 0; i < len(frac); i++ {
			if frac[i] < '0' || frac[i] > '9' {
				return 0, errors.New("USD amount fractional part must contain only digits")
			}
		}
	}
	cents, err := strconv.ParseInt(whole+(frac + "00")[:2], 10, 64)
	if err != nil || cents < 0 || cents > maxAmountCents {
		if maxAmountCents == 100_000_000_000 {
			return 0, errors.New("USD amount must be between $0.00 and $1,000,000,000.00")
		}
		return 0, errors.New("USD amount out of non-negative 64-bit cent bounds")
	}
	return cents, nil
}

func parseStoredOtherAssetUSD(raw json.RawMessage) (int64, error) {
	return parseStoredNonNegativeUSD(raw, 100_000_000_000)
}

func validateOtherAssetPayload(receipt string, parts []string, rawPayload []byte) []IntegrityIssue {
	var rawFields map[string]json.RawMessage
	if err := json.Unmarshal(rawPayload, &rawFields); err != nil || rawFields == nil {
		return []IntegrityIssue{{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "envelope_json",
			Message:    fmt.Sprintf("invalid %s payload at %s: payload must be a JSON object", receipt, formatRecordKey(parts)),
		}}
	}
	var payload struct {
		ID             string           `json:"id"`
		Kind           string           `json:"kind"`
		Name           string           `json:"name"`
		ValuationUSD   *json.RawMessage `json:"valuationUsd"`
		ValuedAsOf     *string          `json:"valuedAsOf"`
		CostBasisUSD   *json.RawMessage `json:"costBasisUsd"`
		CustodyNote    string           `json:"custodyNote"`
		DocumentRefIDs []string         `json:"documentRefIds"`
	}
	if err := json.Unmarshal(rawPayload, &payload); err != nil {
		return []IntegrityIssue{{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "envelope_json",
			Message:    fmt.Sprintf("invalid %s payload at %s: %v", receipt, formatRecordKey(parts), err),
		}}
	}
	var issues []IntegrityIssue
	rawKeys := make([]string, 0, len(rawFields))
	for key := range rawFields {
		rawKeys = append(rawKeys, key)
	}
	sort.Strings(rawKeys)
	for _, key := range rawKeys {
		val := rawFields[key]
		switch key {
		case "id", "kind", "name", "valuationUsd", "valuedAsOf", "costBasisUsd", "custodyNote", "documentRefIds":
			if bytes.Equal(bytes.TrimSpace(val), []byte("null")) {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      key,
					Message:    fmt.Sprintf("%s %s field %q must not be null", receipt, formatRecordKey(parts), key),
				})
			}
		default:
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      key,
				Message:    fmt.Sprintf("%s %s has unknown field %q", receipt, formatRecordKey(parts), key),
			})
		}
	}
	if payload.ID != parts[0] {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "id",
			Message:    fmt.Sprintf("%s %s payload id %q does not match key %q", receipt, formatRecordKey(parts), payload.ID, parts[0]),
		})
	} else if !isOtherAssetSlug(payload.ID) {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "id",
			Message:    fmt.Sprintf("%s %s has invalid other asset id %q", receipt, formatRecordKey(parts), payload.ID),
		})
	}
	switch payload.Kind {
	case "private_business", "vehicle", "boat", "collectible", "crypto_custody", "note":
	default:
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "kind",
			Message:    fmt.Sprintf("%s %s has invalid other asset kind %q", receipt, formatRecordKey(parts), payload.Kind),
		})
	}
	trimmedName := strings.TrimSpace(payload.Name)
	if !utf8.ValidString(payload.Name) || strings.IndexFunc(payload.Name, unicode.IsControl) >= 0 || trimmedName == "" || len(trimmedName) > 160 {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "name",
			Message:    fmt.Sprintf("%s %s has invalid name", receipt, formatRecordKey(parts)),
		})
	}

	hasValuation := payload.ValuationUSD != nil
	hasValuedAsOf := payload.ValuedAsOf != nil
	if hasValuation && !hasValuedAsOf {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "valuedAsOf",
			Message:    fmt.Sprintf("%s %s requires valuedAsOf when valuationUsd is supplied", receipt, formatRecordKey(parts)),
		})
	} else if !hasValuation && hasValuedAsOf {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "valuationUsd",
			Message:    fmt.Sprintf("%s %s requires valuationUsd when valuedAsOf is supplied", receipt, formatRecordKey(parts)),
		})
	}
	if hasValuation {
		if _, err := parseStoredOtherAssetUSD(*payload.ValuationUSD); err != nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "valuationUsd",
				Message:    fmt.Sprintf("%s %s has invalid valuationUsd: %v", receipt, formatRecordKey(parts), err),
			})
		}
	}
	if hasValuedAsOf {
		valuedAsOf := *payload.ValuedAsOf
		if err := ValidateEffectiveAt(valuedAsOf); err != nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "valuedAsOf",
				Message:    fmt.Sprintf("%s %s has invalid valuedAsOf: %v", receipt, formatRecordKey(parts), err),
			})
		} else if year, err := strconv.Atoi(valuedAsOf[:4]); err != nil || year < 1900 || year > 2199 {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "valuedAsOf",
				Message:    fmt.Sprintf("%s %s valuedAsOf year out of range [1900, 2199]", receipt, formatRecordKey(parts)),
			})
		}
	}
	if payload.CostBasisUSD != nil {
		if _, err := parseStoredOtherAssetUSD(*payload.CostBasisUSD); err != nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "costBasisUsd",
				Message:    fmt.Sprintf("%s %s has invalid costBasisUsd: %v", receipt, formatRecordKey(parts), err),
			})
		}
	}
	if payload.CustodyNote != "" {
		badNote := !utf8.ValidString(payload.CustodyNote) || len(payload.CustodyNote) > 2048
		if !badNote {
			for _, r := range payload.CustodyNote {
				if unicode.IsControl(r) && r != '\n' && r != '\t' {
					badNote = true
					break
				}
			}
		}
		if badNote {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "custodyNote",
				Message:    fmt.Sprintf("%s %s has invalid custodyNote", receipt, formatRecordKey(parts)),
			})
		}
	}
	if len(payload.DocumentRefIDs) > 100 {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "documentRefIds",
			Message:    fmt.Sprintf("%s %s documentRefIds exceeds maximum of 100 entries", receipt, formatRecordKey(parts)),
		})
	}
	seenDocs := make(map[string]struct{}, len(payload.DocumentRefIDs))
	for i, docID := range payload.DocumentRefIDs {
		field := fmt.Sprintf("documentRefIds[%d]", i)
		if docID == "" || !utf8.ValidString(docID) || strings.TrimSpace(docID) != docID ||
			strings.IndexFunc(docID, unicode.IsControl) >= 0 || utf8.RuneCountInString(docID) > 128 {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      field,
				Message:    fmt.Sprintf("%s %s has invalid %s", receipt, formatRecordKey(parts), field),
			})
			continue
		}
		if _, dup := seenDocs[docID]; dup {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      field,
				Message:    fmt.Sprintf("%s %s has duplicate %s %q", receipt, formatRecordKey(parts), field, docID),
			})
			continue
		}
		seenDocs[docID] = struct{}{}
	}
	return issues
}
func isStoredInventoryLabel(value string) bool {
	return value != "" && strings.TrimSpace(value) == value && utf8.ValidString(value) && strings.IndexFunc(value, unicode.IsControl) < 0
}

func validateStoredCivilDate(receipt string, parts []string, field, date string) *IntegrityIssue {
	if err := ValidateEffectiveAt(date); err != nil {
		return &IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      field,
			Message:    fmt.Sprintf("%s %s has invalid %s: %v", receipt, formatRecordKey(parts), field, err),
		}
	}
	year, err := strconv.Atoi(date[:4])
	if err != nil || year < 1900 || year > 2199 {
		return &IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      field,
			Message:    fmt.Sprintf("%s %s %s year out of range [1900, 2199]", receipt, formatRecordKey(parts), field),
		}
	}
	return nil
}

func validateInsurancePolicyBeneficiaryTier(receipt string, parts []string, field string, rawTier json.RawMessage, required bool) []IntegrityIssue {
	var rawShares []json.RawMessage
	if err := json.Unmarshal(rawTier, &rawShares); err != nil {
		return []IntegrityIssue{{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      field,
			Message:    fmt.Sprintf("%s %s field %s must be an array", receipt, formatRecordKey(parts), field),
		}}
	}
	if len(rawShares) == 0 {
		if required {
			return []IntegrityIssue{{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      field,
				Message:    fmt.Sprintf("%s %s field %s must include at least one beneficiary", receipt, formatRecordKey(parts), field),
			}}
		}
		return nil
	}
	var issues []IntegrityIssue
	seen := make(map[string]struct{}, len(rawShares))
	var total int64
	allBpsValid := true
	for i, rawShare := range rawShares {
		prefix := fmt.Sprintf("%s[%d]", field, i)
		var shareFields map[string]json.RawMessage
		if err := json.Unmarshal(rawShare, &shareFields); err != nil || shareFields == nil {
			allBpsValid = false
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      prefix,
				Message:    fmt.Sprintf("%s %s field %s must be a JSON object", receipt, formatRecordKey(parts), prefix),
			})
			continue
		}
		shareKeys := make([]string, 0, len(shareFields))
		for k := range shareFields {
			shareKeys = append(shareKeys, k)
		}
		sort.Strings(shareKeys)
		for _, k := range shareKeys {
			switch k {
			case "entityId", "bps":
				if bytes.Equal(bytes.TrimSpace(shareFields[k]), []byte("null")) {
					if k == "bps" {
						allBpsValid = false
					}
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      prefix + "." + k,
						Message:    fmt.Sprintf("%s %s field %s.%s must not be null", receipt, formatRecordKey(parts), prefix, k),
					})
				}
			default:
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      prefix + "." + k,
					Message:    fmt.Sprintf("%s %s field %s has unknown field %q", receipt, formatRecordKey(parts), prefix, k),
				})
			}
		}
		rawEntity, hasEntity := shareFields["entityId"]
		if !hasEntity {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      prefix + ".entityId",
				Message:    fmt.Sprintf("%s %s missing required field %s.entityId", receipt, formatRecordKey(parts), prefix),
			})
		} else if !bytes.Equal(bytes.TrimSpace(rawEntity), []byte("null")) {
			var entityID string
			if err := json.Unmarshal(rawEntity, &entityID); err != nil || !isStoredInventoryLabel(entityID) {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      prefix + ".entityId",
					Message:    fmt.Sprintf("%s %s has invalid %s.entityId", receipt, formatRecordKey(parts), prefix),
				})
			} else if _, dup := seen[entityID]; dup {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      prefix + ".entityId",
					Message:    fmt.Sprintf("%s %s has duplicate %s.entityId %q", receipt, formatRecordKey(parts), prefix, entityID),
				})
			} else {
				seen[entityID] = struct{}{}
			}
		}
		rawBps, hasBps := shareFields["bps"]
		if !hasBps {
			allBpsValid = false
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      prefix + ".bps",
				Message:    fmt.Sprintf("%s %s missing required field %s.bps", receipt, formatRecordKey(parts), prefix),
			})
		} else if !bytes.Equal(bytes.TrimSpace(rawBps), []byte("null")) {
			bps, err := parseExactPositiveInt64(rawBps)
			if err != nil || bps < 1 || bps > 10000 {
				allBpsValid = false
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      prefix + ".bps",
					Message:    fmt.Sprintf("%s %s field %s.bps must be an integer in [1, 10000]", receipt, formatRecordKey(parts), prefix),
				})
			} else {
				total += bps
			}
		}
	}
	if allBpsValid && total != 10000 {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      field,
			Message:    fmt.Sprintf("%s %s field %s basis-point shares must sum to exactly 10000, got %d", receipt, formatRecordKey(parts), field, total),
		})
	}
	return issues
}

func validateInsurancePolicyBeneficiaries(receipt string, parts []string, rawBeneficiaries json.RawMessage) []IntegrityIssue {
	var benefFields map[string]json.RawMessage
	if err := json.Unmarshal(rawBeneficiaries, &benefFields); err != nil || benefFields == nil {
		return []IntegrityIssue{{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "beneficiaries",
			Message:    fmt.Sprintf("%s %s field beneficiaries must be a JSON object", receipt, formatRecordKey(parts)),
		}}
	}
	var issues []IntegrityIssue
	keys := make([]string, 0, len(benefFields))
	for k := range benefFields {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		switch k {
		case "primary", "contingent":
			if bytes.Equal(bytes.TrimSpace(benefFields[k]), []byte("null")) {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      "beneficiaries." + k,
					Message:    fmt.Sprintf("%s %s field beneficiaries.%s must not be null", receipt, formatRecordKey(parts), k),
				})
			}
		default:
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "beneficiaries." + k,
				Message:    fmt.Sprintf("%s %s field beneficiaries has unknown field %q", receipt, formatRecordKey(parts), k),
			})
		}
	}
	rawPrimary, hasPrimary := benefFields["primary"]
	if !hasPrimary {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "beneficiaries.primary",
			Message:    fmt.Sprintf("%s %s beneficiaries must include at least one primary beneficiary", receipt, formatRecordKey(parts)),
		})
	} else if !bytes.Equal(bytes.TrimSpace(rawPrimary), []byte("null")) {
		issues = append(issues, validateInsurancePolicyBeneficiaryTier(receipt, parts, "beneficiaries.primary", rawPrimary, true)...)
	}
	if rawContingent, hasContingent := benefFields["contingent"]; hasContingent && !bytes.Equal(bytes.TrimSpace(rawContingent), []byte("null")) {
		issues = append(issues, validateInsurancePolicyBeneficiaryTier(receipt, parts, "beneficiaries.contingent", rawContingent, false)...)
	}
	return issues
}

func validateInsurancePolicyPayload(receipt string, parts []string, rawPayload []byte) []IntegrityIssue {
	var rawFields map[string]json.RawMessage
	if err := json.Unmarshal(rawPayload, &rawFields); err != nil || rawFields == nil {
		return []IntegrityIssue{{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "envelope_json",
			Message:    fmt.Sprintf("invalid %s payload at %s: payload must be a JSON object", receipt, formatRecordKey(parts)),
		}}
	}
	var payload struct {
		ID                string           `json:"id"`
		Kind              string           `json:"kind"`
		Carrier           string           `json:"carrier"`
		PolicyNumber      string           `json:"policyNumber"`
		EmployerSponsored *bool            `json:"employerSponsored"`
		InsuredEntityID   string           `json:"insuredEntityId"`
		OwnerEntityID     string           `json:"ownerEntityId"`
		LinkedAssetRef    *string          `json:"linkedAssetRef"`
		LinkedExpenseID   *string          `json:"linkedExpenseId"`
		CoverageAmount    *json.RawMessage `json:"coverageAmount"`
		Deductible        *json.RawMessage `json:"deductible"`
		AnnualPremium     *json.RawMessage `json:"annualPremium"`
		RenewalDate       string           `json:"renewalDate"`
		TermEndDate       *string          `json:"termEndDate"`
		Beneficiaries     *json.RawMessage `json:"beneficiaries"`
		DocumentRefIDs    []string         `json:"documentRefIds"`
	}
	if err := json.Unmarshal(rawPayload, &payload); err != nil {
		return []IntegrityIssue{{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "envelope_json",
			Message:    fmt.Sprintf("invalid %s payload at %s: %v", receipt, formatRecordKey(parts), err),
		}}
	}
	var issues []IntegrityIssue
	nullField := map[string]bool{}
	rawKeys := make([]string, 0, len(rawFields))
	for key := range rawFields {
		rawKeys = append(rawKeys, key)
	}
	sort.Strings(rawKeys)
	for _, key := range rawKeys {
		val := rawFields[key]
		switch key {
		case "id", "kind", "carrier", "policyNumber", "employerSponsored",
			"insuredEntityId", "ownerEntityId", "linkedAssetRef", "linkedExpenseId",
			"coverageAmount", "deductible", "annualPremium", "renewalDate",
			"termEndDate", "beneficiaries", "documentRefIds":
			if bytes.Equal(bytes.TrimSpace(val), []byte("null")) {
				nullField[key] = true
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      key,
					Message:    fmt.Sprintf("%s %s field %q must not be null", receipt, formatRecordKey(parts), key),
				})
			}
		default:
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      key,
				Message:    fmt.Sprintf("%s %s has unknown field %q", receipt, formatRecordKey(parts), key),
			})
		}
	}

	if payload.ID != parts[0] {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "id",
			Message:    fmt.Sprintf("%s %s payload id %q does not match key %q", receipt, formatRecordKey(parts), payload.ID, parts[0]),
		})
	} else if !isOtherAssetSlug(payload.ID) {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "id",
			Message:    fmt.Sprintf("%s %s has invalid insurance policy id %q", receipt, formatRecordKey(parts), payload.ID),
		})
	}

	switch payload.Kind {
	case "term_life", "perm_life", "disability", "umbrella", "home", "auto", "ltc":
	default:
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "kind",
			Message:    fmt.Sprintf("%s %s has invalid insurance policy kind %q", receipt, formatRecordKey(parts), payload.Kind),
		})
	}

	trimmedCarrier := strings.TrimSpace(payload.Carrier)
	if !utf8.ValidString(payload.Carrier) || strings.IndexFunc(payload.Carrier, unicode.IsControl) >= 0 || trimmedCarrier == "" || len(trimmedCarrier) > 120 {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "carrier",
			Message:    fmt.Sprintf("%s %s has invalid carrier", receipt, formatRecordKey(parts)),
		})
	}

	trimmedPolicyNumber := strings.TrimSpace(payload.PolicyNumber)
	if !utf8.ValidString(payload.PolicyNumber) || strings.IndexFunc(payload.PolicyNumber, unicode.IsControl) >= 0 || trimmedPolicyNumber == "" || len(trimmedPolicyNumber) > 80 {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "policyNumber",
			Message:    fmt.Sprintf("%s %s has invalid policyNumber", receipt, formatRecordKey(parts)),
		})
	}

	if payload.EmployerSponsored == nil && !nullField["employerSponsored"] {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "employerSponsored",
			Message:    fmt.Sprintf("%s %s missing required boolean field employerSponsored", receipt, formatRecordKey(parts)),
		})
	}

	if !isStoredInventoryLabel(payload.InsuredEntityID) {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "insuredEntityId",
			Message:    fmt.Sprintf("%s %s has invalid insuredEntityId", receipt, formatRecordKey(parts)),
		})
	}
	if !isStoredInventoryLabel(payload.OwnerEntityID) {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "ownerEntityId",
			Message:    fmt.Sprintf("%s %s has invalid ownerEntityId", receipt, formatRecordKey(parts)),
		})
	}

	if payload.LinkedAssetRef != nil {
		kind, _, err := parseCanonicalAssetRef(*payload.LinkedAssetRef)
		if err != nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "linkedAssetRef",
				Message:    fmt.Sprintf("%s %s has invalid linkedAssetRef: %v", receipt, formatRecordKey(parts), err),
			})
		} else {
			switch kind {
			case "property", "other", "account", "grant":
			default:
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      "linkedAssetRef",
					Message:    fmt.Sprintf("%s %s linkedAssetRef prefix %q must be property, other, account, or grant", receipt, formatRecordKey(parts), kind),
				})
			}
		}
	}

	if payload.LinkedExpenseID != nil && !isStoredInventoryLabel(*payload.LinkedExpenseID) {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "linkedExpenseId",
			Message:    fmt.Sprintf("%s %s has invalid linkedExpenseId", receipt, formatRecordKey(parts)),
		})
	}

	if payload.CoverageAmount == nil {
		if !nullField["coverageAmount"] {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "coverageAmount",
				Message:    fmt.Sprintf("%s %s missing required field coverageAmount", receipt, formatRecordKey(parts)),
			})
		}
	} else if cents, err := parseStoredNonNegativeUSD(*payload.CoverageAmount, 100_000_000_000); err != nil || cents <= 0 {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "coverageAmount",
			Message:    fmt.Sprintf("%s %s has invalid coverageAmount: must be strictly greater than $0.00 and at most $1,000,000,000.00", receipt, formatRecordKey(parts)),
		})
	}

	if payload.Deductible == nil {
		if !nullField["deductible"] {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "deductible",
				Message:    fmt.Sprintf("%s %s missing required field deductible", receipt, formatRecordKey(parts)),
			})
		}
	} else if _, err := parseStoredNonNegativeUSD(*payload.Deductible, math.MaxInt64); err != nil {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "deductible",
			Message:    fmt.Sprintf("%s %s has invalid deductible: %v", receipt, formatRecordKey(parts), err),
		})
	}

	if payload.AnnualPremium == nil {
		if !nullField["annualPremium"] {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "annualPremium",
				Message:    fmt.Sprintf("%s %s missing required field annualPremium", receipt, formatRecordKey(parts)),
			})
		}
	} else if _, err := parseStoredNonNegativeUSD(*payload.AnnualPremium, math.MaxInt64); err != nil {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "annualPremium",
			Message:    fmt.Sprintf("%s %s has invalid annualPremium: %v", receipt, formatRecordKey(parts), err),
		})
	}

	if issue := validateStoredCivilDate(receipt, parts, "renewalDate", payload.RenewalDate); issue != nil {
		issues = append(issues, *issue)
	}

	switch payload.Kind {
	case "term_life":
		if payload.TermEndDate == nil {
			if !nullField["termEndDate"] {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      "termEndDate",
					Message:    fmt.Sprintf("%s %s requires termEndDate for term_life policies", receipt, formatRecordKey(parts)),
				})
			}
		} else if issue := validateStoredCivilDate(receipt, parts, "termEndDate", *payload.TermEndDate); issue != nil {
			issues = append(issues, *issue)
		}
	case "perm_life":
		if payload.TermEndDate != nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "termEndDate",
				Message:    fmt.Sprintf("%s %s must omit termEndDate for perm_life policies", receipt, formatRecordKey(parts)),
			})
		}
	default:
		if payload.TermEndDate != nil {
			if issue := validateStoredCivilDate(receipt, parts, "termEndDate", *payload.TermEndDate); issue != nil {
				issues = append(issues, *issue)
			}
		}
	}

	if payload.Beneficiaries != nil && !nullField["beneficiaries"] {
		issues = append(issues, validateInsurancePolicyBeneficiaries(receipt, parts, *payload.Beneficiaries)...)
	}

	if len(payload.DocumentRefIDs) > 100 {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "documentRefIds",
			Message:    fmt.Sprintf("%s %s documentRefIds exceeds maximum of 100 entries", receipt, formatRecordKey(parts)),
		})
	}
	seenDocs := make(map[string]struct{}, len(payload.DocumentRefIDs))
	for i, docID := range payload.DocumentRefIDs {
		field := fmt.Sprintf("documentRefIds[%d]", i)
		if docID == "" || !utf8.ValidString(docID) || strings.TrimSpace(docID) != docID ||
			strings.IndexFunc(docID, unicode.IsControl) >= 0 || utf8.RuneCountInString(docID) > 128 {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      field,
				Message:    fmt.Sprintf("%s %s has invalid %s", receipt, formatRecordKey(parts), field),
			})
			continue
		}
		if _, dup := seenDocs[docID]; dup {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      field,
				Message:    fmt.Sprintf("%s %s has duplicate %s %q", receipt, formatRecordKey(parts), field, docID),
			})
			continue
		}
		seenDocs[docID] = struct{}{}
	}
	return issues
}

func parseExactNonNegativeInt64(raw json.RawMessage) (int64, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return 0, errors.New("value must be a non-negative integer")
	}
	if len(trimmed) == 1 && trimmed[0] == '0' {
		return 0, nil
	}
	if trimmed[0] < '1' || trimmed[0] > '9' {
		return 0, errors.New("value must be a non-negative integer")
	}
	for i := 1; i < len(trimmed); i++ {
		if trimmed[i] < '0' || trimmed[i] > '9' {
			return 0, errors.New("value must be a non-negative integer")
		}
	}
	n, err := strconv.ParseInt(string(trimmed), 10, 64)
	if err != nil || n < 0 {
		return 0, errors.New("value must be a non-negative int64")
	}
	return n, nil
}

func isStoredMandateAssetClass(assetClass string) bool {
	switch assetClass {
	case "us_equity", "intl_equity", "bonds", "reit", "cash", "other":
		return true
	default:
		return false
	}
}

func isStoredMandateTaxPriorityToken(token string) bool {
	switch token {
	case "emergency_cash", "high_interest_debt", "401k_match", "hsa", "roth_ira", "401k_max", "529", "taxable_brokerage":
		return true
	default:
		return false
	}
}

func validateHouseholdMandatePayload(receipt string, parts []string, rawPayload []byte) []IntegrityIssue {
	var rawFields map[string]json.RawMessage
	if err := json.Unmarshal(rawPayload, &rawFields); err != nil || rawFields == nil {
		return []IntegrityIssue{{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "envelope_json",
			Message:    fmt.Sprintf("invalid %s payload at %s: payload must be a JSON object", receipt, formatRecordKey(parts)),
		}}
	}

	const maxMandateUSDCents int64 = 100_000_000_000
	var issues []IntegrityIssue
	nullField := map[string]bool{}

	rawKeys := make([]string, 0, len(rawFields))
	for key := range rawFields {
		rawKeys = append(rawKeys, key)
	}
	sort.Strings(rawKeys)
	for _, key := range rawKeys {
		val := rawFields[key]
		switch key {
		case "cashReserveFloor", "cashReserveTarget", "monthlyInvestTarget",
			"allocationTargets", "maxSingleStockBps", "minUmbrellaCoverageRatioBps",
			"taxPriorityOrder", "alertMaterialityUsd", "familyPriorities":
			if bytes.Equal(bytes.TrimSpace(val), []byte("null")) {
				nullField[key] = true
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      key,
					Message:    fmt.Sprintf("%s %s field %q must not be null", receipt, formatRecordKey(parts), key),
				})
			}
		default:
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      key,
				Message:    fmt.Sprintf("%s %s has unknown field %q", receipt, formatRecordKey(parts), key),
			})
		}
	}

	var floorCents, targetCents int64
	floorOK, targetOK := false, false
	if rawFloor, hasFloor := rawFields["cashReserveFloor"]; !hasFloor {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "cashReserveFloor",
			Message:    fmt.Sprintf("%s %s missing required field cashReserveFloor", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["cashReserveFloor"] {
		c, err := parseStoredNonNegativeUSD(rawFloor, maxMandateUSDCents)
		if err != nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "cashReserveFloor",
				Message:    fmt.Sprintf("%s %s has invalid cashReserveFloor: %v", receipt, formatRecordKey(parts), err),
			})
		} else {
			floorCents = c
			floorOK = true
		}
	}

	if rawTarget, hasTarget := rawFields["cashReserveTarget"]; !hasTarget {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "cashReserveTarget",
			Message:    fmt.Sprintf("%s %s missing required field cashReserveTarget", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["cashReserveTarget"] {
		c, err := parseStoredNonNegativeUSD(rawTarget, maxMandateUSDCents)
		if err != nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "cashReserveTarget",
				Message:    fmt.Sprintf("%s %s has invalid cashReserveTarget: %v", receipt, formatRecordKey(parts), err),
			})
		} else {
			targetCents = c
			targetOK = true
		}
	}

	if floorOK && targetOK && targetCents < floorCents {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "cashReserveTarget",
			Message:    fmt.Sprintf("%s %s cashReserveTarget must be greater than or equal to cashReserveFloor", receipt, formatRecordKey(parts)),
		})
	}

	if rawMonthly, hasMonthly := rawFields["monthlyInvestTarget"]; !hasMonthly {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "monthlyInvestTarget",
			Message:    fmt.Sprintf("%s %s missing required field monthlyInvestTarget", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["monthlyInvestTarget"] {
		if _, err := parseStoredNonNegativeUSD(rawMonthly, maxMandateUSDCents); err != nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "monthlyInvestTarget",
				Message:    fmt.Sprintf("%s %s has invalid monthlyInvestTarget: %v", receipt, formatRecordKey(parts), err),
			})
		}
	}

	if rawTargets, hasTargets := rawFields["allocationTargets"]; !hasTargets {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "allocationTargets",
			Message:    fmt.Sprintf("%s %s missing required field allocationTargets", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["allocationTargets"] {
		var rawItems []json.RawMessage
		if err := json.Unmarshal(rawTargets, &rawItems); err != nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "allocationTargets",
				Message:    fmt.Sprintf("%s %s field allocationTargets must be an array", receipt, formatRecordKey(parts)),
			})
		} else if len(rawItems) < 1 || len(rawItems) > 6 {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "allocationTargets",
				Message:    fmt.Sprintf("%s %s field allocationTargets must contain between 1 and 6 asset classes", receipt, formatRecordKey(parts)),
			})
		} else {
			seenClasses := make(map[string]struct{}, len(rawItems))
			var totalBps int64
			allTargetBpsValid := true
			for i, rawItem := range rawItems {
				prefix := fmt.Sprintf("allocationTargets[%d]", i)
				var itemFields map[string]json.RawMessage
				if err := json.Unmarshal(rawItem, &itemFields); err != nil || itemFields == nil {
					allTargetBpsValid = false
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      prefix,
						Message:    fmt.Sprintf("%s %s field %s must be a JSON object", receipt, formatRecordKey(parts), prefix),
					})
					continue
				}
				itemKeys := make([]string, 0, len(itemFields))
				for k := range itemFields {
					itemKeys = append(itemKeys, k)
				}
				sort.Strings(itemKeys)
				itemNull := map[string]bool{}
				for _, k := range itemKeys {
					switch k {
					case "assetClass", "targetBps", "bandBps":
						if bytes.Equal(bytes.TrimSpace(itemFields[k]), []byte("null")) {
							itemNull[k] = true
							if k == "targetBps" {
								allTargetBpsValid = false
							}
							issues = append(issues, IntegrityIssue{
								Code:       "invalid_json",
								Collection: receipt,
								Key:        parts,
								Field:      prefix + "." + k,
								Message:    fmt.Sprintf("%s %s field %s.%s must not be null", receipt, formatRecordKey(parts), prefix, k),
							})
						}
					default:
						issues = append(issues, IntegrityIssue{
							Code:       "invalid_json",
							Collection: receipt,
							Key:        parts,
							Field:      prefix + "." + k,
							Message:    fmt.Sprintf("%s %s field %s has unknown field %q", receipt, formatRecordKey(parts), prefix, k),
						})
					}
				}
				rawClass, hasClass := itemFields["assetClass"]
				if !hasClass {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      prefix + ".assetClass",
						Message:    fmt.Sprintf("%s %s missing required field %s.assetClass", receipt, formatRecordKey(parts), prefix),
					})
				} else if !itemNull["assetClass"] {
					var assetClass string
					if err := json.Unmarshal(rawClass, &assetClass); err != nil || !isStoredMandateAssetClass(assetClass) {
						issues = append(issues, IntegrityIssue{
							Code:       "invalid_json",
							Collection: receipt,
							Key:        parts,
							Field:      prefix + ".assetClass",
							Message:    fmt.Sprintf("%s %s has invalid %s.assetClass", receipt, formatRecordKey(parts), prefix),
						})
					} else if _, dup := seenClasses[assetClass]; dup {
						issues = append(issues, IntegrityIssue{
							Code:       "invalid_json",
							Collection: receipt,
							Key:        parts,
							Field:      prefix + ".assetClass",
							Message:    fmt.Sprintf("%s %s has duplicate %s.assetClass %q", receipt, formatRecordKey(parts), prefix, assetClass),
						})
					} else {
						seenClasses[assetClass] = struct{}{}
					}
				}
				rawTargetBps, hasTargetBps := itemFields["targetBps"]
				if !hasTargetBps {
					allTargetBpsValid = false
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      prefix + ".targetBps",
						Message:    fmt.Sprintf("%s %s missing required field %s.targetBps", receipt, formatRecordKey(parts), prefix),
					})
				} else if !itemNull["targetBps"] {
					bps, err := parseExactNonNegativeInt64(rawTargetBps)
					if err != nil || bps > 10000 {
						allTargetBpsValid = false
						issues = append(issues, IntegrityIssue{
							Code:       "invalid_json",
							Collection: receipt,
							Key:        parts,
							Field:      prefix + ".targetBps",
							Message:    fmt.Sprintf("%s %s field %s.targetBps must be an integer in [0, 10000]", receipt, formatRecordKey(parts), prefix),
						})
					} else {
						totalBps += bps
					}
				}
				rawBandBps, hasBandBps := itemFields["bandBps"]
				if !hasBandBps {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      prefix + ".bandBps",
						Message:    fmt.Sprintf("%s %s missing required field %s.bandBps", receipt, formatRecordKey(parts), prefix),
					})
				} else if !itemNull["bandBps"] {
					bps, err := parseExactNonNegativeInt64(rawBandBps)
					if err != nil || bps > 10000 {
						issues = append(issues, IntegrityIssue{
							Code:       "invalid_json",
							Collection: receipt,
							Key:        parts,
							Field:      prefix + ".bandBps",
							Message:    fmt.Sprintf("%s %s field %s.bandBps must be an integer in [0, 10000]", receipt, formatRecordKey(parts), prefix),
						})
					}
				}
			}
			if allTargetBpsValid && totalBps != 10000 {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      "allocationTargets",
					Message:    fmt.Sprintf("%s %s field allocationTargets targetBps must sum to exactly 10000, got %d", receipt, formatRecordKey(parts), totalBps),
				})
			}
		}
	}

	if rawMaxStock, hasMaxStock := rawFields["maxSingleStockBps"]; !hasMaxStock {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "maxSingleStockBps",
			Message:    fmt.Sprintf("%s %s missing required field maxSingleStockBps", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["maxSingleStockBps"] {
		bps, err := parseExactPositiveInt64(rawMaxStock)
		if err != nil || bps < 1 || bps > 10000 {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "maxSingleStockBps",
				Message:    fmt.Sprintf("%s %s field maxSingleStockBps must be an integer in [1, 10000]", receipt, formatRecordKey(parts)),
			})
		}
	}

	if rawUmbrella, hasUmbrella := rawFields["minUmbrellaCoverageRatioBps"]; !hasUmbrella {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "minUmbrellaCoverageRatioBps",
			Message:    fmt.Sprintf("%s %s missing required field minUmbrellaCoverageRatioBps", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["minUmbrellaCoverageRatioBps"] {
		bps, err := parseExactNonNegativeInt64(rawUmbrella)
		if err != nil || bps > 100000 {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "minUmbrellaCoverageRatioBps",
				Message:    fmt.Sprintf("%s %s field minUmbrellaCoverageRatioBps must be an integer in [0, 100000]", receipt, formatRecordKey(parts)),
			})
		}
	}

	if rawTaxOrder, hasTaxOrder := rawFields["taxPriorityOrder"]; !hasTaxOrder {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "taxPriorityOrder",
			Message:    fmt.Sprintf("%s %s missing required field taxPriorityOrder", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["taxPriorityOrder"] {
		var rawTokens []json.RawMessage
		if err := json.Unmarshal(rawTaxOrder, &rawTokens); err != nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "taxPriorityOrder",
				Message:    fmt.Sprintf("%s %s field taxPriorityOrder must be an array", receipt, formatRecordKey(parts)),
			})
		} else if len(rawTokens) < 1 || len(rawTokens) > 8 {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "taxPriorityOrder",
				Message:    fmt.Sprintf("%s %s field taxPriorityOrder must contain between 1 and 8 canonical tokens", receipt, formatRecordKey(parts)),
			})
		} else {
			seenTokens := make(map[string]struct{}, len(rawTokens))
			for i, rawTok := range rawTokens {
				field := fmt.Sprintf("taxPriorityOrder[%d]", i)
				if bytes.Equal(bytes.TrimSpace(rawTok), []byte("null")) {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      field,
						Message:    fmt.Sprintf("%s %s field %s must not be null", receipt, formatRecordKey(parts), field),
					})
					continue
				}
				var tok string
				if err := json.Unmarshal(rawTok, &tok); err != nil || !isStoredMandateTaxPriorityToken(tok) {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      field,
						Message:    fmt.Sprintf("%s %s has invalid %s token", receipt, formatRecordKey(parts), field),
					})
					continue
				}
				if _, dup := seenTokens[tok]; dup {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      field,
						Message:    fmt.Sprintf("%s %s has duplicate %s token %q", receipt, formatRecordKey(parts), field, tok),
					})
					continue
				}
				seenTokens[tok] = struct{}{}
			}
		}
	}

	if rawMat, hasMat := rawFields["alertMaterialityUsd"]; !hasMat {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "alertMaterialityUsd",
			Message:    fmt.Sprintf("%s %s missing required field alertMaterialityUsd", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["alertMaterialityUsd"] {
		if _, err := parseStoredNonNegativeUSD(rawMat, maxMandateUSDCents); err != nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "alertMaterialityUsd",
				Message:    fmt.Sprintf("%s %s has invalid alertMaterialityUsd: %v", receipt, formatRecordKey(parts), err),
			})
		}
	}

	if rawPriorities, hasPriorities := rawFields["familyPriorities"]; !hasPriorities {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "familyPriorities",
			Message:    fmt.Sprintf("%s %s missing required field familyPriorities", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["familyPriorities"] {
		var rawItems []json.RawMessage
		if err := json.Unmarshal(rawPriorities, &rawItems); err != nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "familyPriorities",
				Message:    fmt.Sprintf("%s %s field familyPriorities must be an array", receipt, formatRecordKey(parts)),
			})
		} else if len(rawItems) > 20 {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "familyPriorities",
				Message:    fmt.Sprintf("%s %s field familyPriorities exceeds maximum of 20 entries", receipt, formatRecordKey(parts)),
			})
		} else {
			seenPriorities := make(map[string]struct{}, len(rawItems))
			for i, rawItem := range rawItems {
				field := fmt.Sprintf("familyPriorities[%d]", i)
				if bytes.Equal(bytes.TrimSpace(rawItem), []byte("null")) {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      field,
						Message:    fmt.Sprintf("%s %s field %s must not be null", receipt, formatRecordKey(parts), field),
					})
					continue
				}
				var item string
				if err := json.Unmarshal(rawItem, &item); err != nil {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      field,
						Message:    fmt.Sprintf("%s %s field %s must be a string", receipt, formatRecordKey(parts), field),
					})
					continue
				}
				trimmed := strings.TrimSpace(item)
				if !utf8.ValidString(item) || strings.IndexFunc(item, unicode.IsControl) >= 0 || len(trimmed) == 0 || len(trimmed) > 160 {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      field,
						Message:    fmt.Sprintf("%s %s has invalid %s", receipt, formatRecordKey(parts), field),
					})
					continue
				}
				if _, dup := seenPriorities[trimmed]; dup {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      field,
						Message:    fmt.Sprintf("%s %s has duplicate %s", receipt, formatRecordKey(parts), field),
					})
					continue
				}
				seenPriorities[trimmed] = struct{}{}
			}
		}
	}

	return issues
}

func isASCIIAlnum(b byte) bool {
	return ('a' <= b && b <= 'z') || ('A' <= b && b <= 'Z') || ('0' <= b && b <= '9')
}

func isValidC6RecordID(id string) bool {
	if len(id) == 0 || len(id) > 64 || !isASCIIAlnum(id[0]) {
		return false
	}
	for i := 1; i < len(id); i++ {
		b := id[i]
		if !isASCIIAlnum(b) && b != '.' && b != '_' && b != ':' && b != '-' {
			return false
		}
	}
	return true
}

func isValidC6ExceptionFingerprint(fp string) bool {
	if len(fp) == 0 || len(fp) > 128 || !isASCIIAlnum(fp[0]) {
		return false
	}
	for i := 1; i < len(fp); i++ {
		b := fp[i]
		if !isASCIIAlnum(b) && b != '.' && b != '_' && b != ':' && b != '/' && b != '-' {
			return false
		}
	}
	return true
}

func isValidC6DocumentID(id string) bool {
	return id != "" && utf8.ValidString(id) && strings.TrimSpace(id) == id &&
		strings.IndexFunc(id, unicode.IsControl) < 0 && utf8.RuneCountInString(id) <= 128
}

func isValidC6TickerSymbol(raw string) bool {
	s := strings.TrimSpace(raw)
	if len(s) == 0 || len(s) > 10 {
		return false
	}
	prevSep := true
	for i := 0; i < len(s); i++ {
		b := s[i]
		if isASCIIAlnum(b) {
			prevSep = false
		} else if (b == '.' || b == '-') && !prevSep {
			prevSep = true
		} else {
			return false
		}
	}
	return !prevSep
}

func checkC6ObjectFields(
	receipt string,
	parts []string,
	prefix string,
	rawFields map[string]json.RawMessage,
	allowed map[string]struct{},
) (map[string]bool, []IntegrityIssue) {
	nullField := map[string]bool{}
	var issues []IntegrityIssue
	keys := make([]string, 0, len(rawFields))
	for k := range rawFields {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		fullField := k
		if prefix != "" {
			fullField = prefix + "." + k
		}
		if _, ok := allowed[k]; !ok {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      fullField,
				Message:    fmt.Sprintf("%s %s has unknown field %q", receipt, formatRecordKey(parts), fullField),
			})
			continue
		}
		if bytes.Equal(bytes.TrimSpace(rawFields[k]), []byte("null")) {
			nullField[k] = true
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      fullField,
				Message:    fmt.Sprintf("%s %s field %q must not be null", receipt, formatRecordKey(parts), fullField),
			})
		}
	}
	return nullField, issues
}

func validateC6TextField(receipt string, parts []string, field string, raw json.RawMessage, maxBytes int) *IntegrityIssue {
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return &IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      field,
			Message:    fmt.Sprintf("%s %s field %s must be a string", receipt, formatRecordKey(parts), field),
		}
	}
	trimmed := strings.TrimSpace(s)
	if !utf8.ValidString(s) || strings.IndexFunc(s, unicode.IsControl) >= 0 || len(trimmed) == 0 || len(trimmed) > maxBytes {
		return &IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      field,
			Message:    fmt.Sprintf("%s %s has invalid %s", receipt, formatRecordKey(parts), field),
		}
	}
	return nil
}

func validateC6CivilDate(receipt string, parts []string, field string, raw json.RawMessage) (string, *IntegrityIssue) {
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return "", &IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      field,
			Message:    fmt.Sprintf("%s %s field %s must be a YYYY-MM-DD string", receipt, formatRecordKey(parts), field),
		}
	}
	if err := ValidateEffectiveAt(s); err != nil {
		return "", &IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      field,
			Message:    fmt.Sprintf("%s %s has invalid %s: %v", receipt, formatRecordKey(parts), field, err),
		}
	}
	return s, nil
}

func validateC6UTCInstant(receipt string, parts []string, field string, raw json.RawMessage) (time.Time, *IntegrityIssue) {
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return time.Time{}, &IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      field,
			Message:    fmt.Sprintf("%s %s field %s must be a UTC RFC3339 string", receipt, formatRecordKey(parts), field),
		}
	}
	if !strings.HasSuffix(s, "Z") {
		return time.Time{}, &IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      field,
			Message:    fmt.Sprintf("%s %s field %s must be a UTC timestamp ending in Z", receipt, formatRecordKey(parts), field),
		}
	}
	t, err := ValidateRecordedAt(s)
	if err != nil {
		return time.Time{}, &IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      field,
			Message:    fmt.Sprintf("%s %s has invalid %s: %v", receipt, formatRecordKey(parts), field, err),
		}
	}
	return t, nil
}

func validateC6ApprovedBy(receipt string, parts []string, field string, raw json.RawMessage, minLen, maxLen int) ([]string, []IntegrityIssue) {
	var rawItems []json.RawMessage
	if err := json.Unmarshal(raw, &rawItems); err != nil {
		return nil, []IntegrityIssue{{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      field,
			Message:    fmt.Sprintf("%s %s field %s must be an array", receipt, formatRecordKey(parts), field),
		}}
	}
	var issues []IntegrityIssue
	if len(rawItems) < minLen || len(rawItems) > maxLen {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      field,
			Message:    fmt.Sprintf("%s %s field %s must contain between %d and %d entries", receipt, formatRecordKey(parts), field, minLen, maxLen),
		})
	}
	seen := make(map[string]struct{}, len(rawItems))
	out := make([]string, 0, len(rawItems))
	for i, itemRaw := range rawItems {
		itemField := fmt.Sprintf("%s[%d]", field, i)
		if bytes.Equal(bytes.TrimSpace(itemRaw), []byte("null")) {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      itemField,
				Message:    fmt.Sprintf("%s %s field %s must not be null", receipt, formatRecordKey(parts), itemField),
			})
			continue
		}
		var id string
		if err := json.Unmarshal(itemRaw, &id); err != nil || !isValidC6DocumentID(id) {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      itemField,
				Message:    fmt.Sprintf("%s %s has invalid %s", receipt, formatRecordKey(parts), itemField),
			})
			continue
		}
		if _, dup := seen[id]; dup {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      itemField,
				Message:    fmt.Sprintf("%s %s has duplicate %s %q", receipt, formatRecordKey(parts), itemField, id),
			})
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out, issues
}

var c6ChangeProposalOpDomains = map[string]string{
	"save-household-entity":     "household-entity",
	"archive-household-entity":  "household-entity",
	"save-estate-instrument":    "estate-instrument",
	"archive-estate-instrument": "estate-instrument",
	"save-ownership-edge":       "ownership-edge",
	"archive-ownership-edge":    "ownership-edge",
	"save-document-ref":         "document-ref",
	"archive-document-ref":      "document-ref",
	"save-advisor-contact":      "advisor-contact",
	"archive-advisor-contact":   "advisor-contact",
	"save-other-asset":          "other-asset",
	"archive-other-asset":       "other-asset",
	"save-insurance-policy":     "insurance-policy",
	"archive-insurance-policy":  "insurance-policy",
	"save-household-mandate":    "household-mandate",
	"archive-household-mandate": "household-mandate",
	"save-household-goal":       "household-goal",
	"archive-household-goal":    "household-goal",
	"save-life-event":           "household-life-event",
	"archive-life-event":        "household-life-event",
	"save-baseline-plan":        "baseline-plan",
	"archive-baseline-plan":     "baseline-plan",
}

var (
	c6TargetRefAllowedFields = map[string]struct{}{
		"domain": {}, "keyParts": {},
	}
	c6OperationAllowedFields = map[string]struct{}{
		"op": {}, "targetRef": {}, "expectedRevision": {}, "effectiveAt": {}, "payload": {},
	}
	c6CommittedRevAllowedFields = map[string]struct{}{
		"index": {}, "op": {}, "targetRef": {}, "revision": {}, "status": {}, "effectiveAt": {}, "recordedAt": {},
	}
	c6ChangeProposalAllowedFields = map[string]struct{}{
		"id": {}, "status": {}, "title": {}, "summary": {}, "sourceDocumentRefId": {},
		"proposedBy": {}, "proposedAt": {}, "effectiveAt": {}, "operations": {},
		"approvedBy": {}, "standingAuthId": {}, "standingAuthRevision": {},
		"committedAt": {}, "committedRevisions": {},
		"rejectedBy": {}, "rejectedAt": {}, "rejectionReason": {},
	}
	c6DecisionAlternativeAllowedFields = map[string]struct{}{
		"title": {}, "summary": {}, "rejectedReason": {},
	}
	c6VerificationRuleAllowedFields = map[string]struct{}{
		"kind": {}, "windowStart": {}, "windowEnd": {}, "expectedAmount": {},
		"tolerance": {}, "matchMode": {}, "allowExceed": {},
		"direction": {}, "destination": {}, "payeeContains": {}, "category": {},
		"fromAccount": {}, "toAccount": {},
		"accountId": {}, "side": {}, "symbol": {},
		"earnerId": {}, "metric": {},
	}
	c6DecisionRecordAllowedFields = map[string]struct{}{
		"id": {}, "title": {}, "status": {}, "category": {}, "snapshotDigest": {},
		"receiptId": {}, "summary": {}, "rationale": {}, "alternatives": {},
		"approvedBy": {}, "decidedAt": {}, "verificationRule": {}, "verifiedAt": {},
	}
	c6ExceptionStateAllowedFields = map[string]struct{}{
		"fingerprint": {}, "status": {}, "snoozedUntil": {}, "note": {}, "updatedBy": {},
		"financial": {},
	}
	c6FinancialExceptionDetailAllowedFields = map[string]struct{}{
		"category": {}, "domain": {}, "severity": {}, "closeBlocking": {},
		"financialImpact": {}, "period": {}, "affectedTargets": {},
		"evidenceSummary": {}, "sourceRule": {}, "autoResolved": {}, "resolvedReason": {},
	}
)

func validateC6TargetRef(
	receipt string,
	parts []string,
	prefix string,
	expectedDomain string,
	raw json.RawMessage,
) (string, []string, []IntegrityIssue) {
	var refFields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &refFields); err != nil || refFields == nil {
		return "", nil, []IntegrityIssue{{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      prefix,
			Message:    fmt.Sprintf("%s %s field %s must be a JSON object", receipt, formatRecordKey(parts), prefix),
		}}
	}
	nullField, issues := checkC6ObjectFields(receipt, parts, prefix, refFields, c6TargetRefAllowedFields)

	var domain string
	if rawDom, ok := refFields["domain"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      prefix + ".domain",
			Message:    fmt.Sprintf("%s %s missing required field %s.domain", receipt, formatRecordKey(parts), prefix),
		})
	} else if !nullField["domain"] {
		if err := json.Unmarshal(rawDom, &domain); err != nil || domain == "" {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      prefix + ".domain",
				Message:    fmt.Sprintf("%s %s has invalid %s.domain", receipt, formatRecordKey(parts), prefix),
			})
		} else if expectedDomain != "" && domain != expectedDomain {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      prefix + ".domain",
				Message:    fmt.Sprintf("%s %s field %s.domain %q does not match expected domain %q", receipt, formatRecordKey(parts), prefix, domain, expectedDomain),
			})
		}
	}

	var keyParts []string
	if rawKP, ok := refFields["keyParts"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      prefix + ".keyParts",
			Message:    fmt.Sprintf("%s %s missing required field %s.keyParts", receipt, formatRecordKey(parts), prefix),
		})
	} else if !nullField["keyParts"] {
		var rawItems []json.RawMessage
		if err := json.Unmarshal(rawKP, &rawItems); err != nil || len(rawItems) != 1 {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      prefix + ".keyParts",
				Message:    fmt.Sprintf("%s %s field %s.keyParts must be an array of length 1", receipt, formatRecordKey(parts), prefix),
			})
		} else if bytes.Equal(bytes.TrimSpace(rawItems[0]), []byte("null")) {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      prefix + ".keyParts[0]",
				Message:    fmt.Sprintf("%s %s field %s.keyParts[0] must not be null", receipt, formatRecordKey(parts), prefix),
			})
		} else {
			var kp string
			if err := json.Unmarshal(rawItems[0], &kp); err != nil {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      prefix + ".keyParts[0]",
					Message:    fmt.Sprintf("%s %s field %s.keyParts[0] must be a string", receipt, formatRecordKey(parts), prefix),
				})
			} else {
				keyParts = []string{kp}
				domToCheck := expectedDomain
				if domToCheck == "" {
					domToCheck = domain
				}
				validKP := true
				switch domToCheck {
				case "household-mandate":
					validKP = kp == "default"
				case "ownership-edge":
					kind, _, err := parseCanonicalAssetRef(kp)
					validKP = err == nil && isCanonicalAssetKind(kind)
				case "household-entity", "estate-instrument":
					validKP = isStoredInventoryLabel(kp)
				case "household-goal", "household-life-event", "baseline-plan":
					validKP = isValidC6RecordID(kp)
				default:
					validKP = isValidC6DocumentID(kp)
				}
				if !validKP {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      prefix + ".keyParts[0]",
						Message:    fmt.Sprintf("%s %s has invalid %s.keyParts[0] %q", receipt, formatRecordKey(parts), prefix, kp),
					})
				}
			}
		}
	}
	return domain, keyParts, issues
}

type validatedC6ProposalOp struct {
	op       string
	domain   string
	keyParts []string
}

func validateChangeProposalPayload(receipt string, parts []string, rawPayload []byte) []IntegrityIssue {
	var rawFields map[string]json.RawMessage
	if err := json.Unmarshal(rawPayload, &rawFields); err != nil || rawFields == nil {
		return []IntegrityIssue{{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "envelope_json",
			Message:    fmt.Sprintf("invalid %s payload at %s: payload must be a JSON object", receipt, formatRecordKey(parts)),
		}}
	}
	nullField, issues := checkC6ObjectFields(receipt, parts, "", rawFields, c6ChangeProposalAllowedFields)

	if rawID, ok := rawFields["id"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "id",
			Message:    fmt.Sprintf("%s %s missing required field id", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["id"] {
		var id string
		if err := json.Unmarshal(rawID, &id); err != nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "id",
				Message:    fmt.Sprintf("%s %s field id must be a string", receipt, formatRecordKey(parts)),
			})
		} else if id != parts[0] {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "id",
				Message:    fmt.Sprintf("%s %s payload id %q does not match key %q", receipt, formatRecordKey(parts), id, parts[0]),
			})
		} else if !isValidC6RecordID(id) {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "id",
				Message:    fmt.Sprintf("%s %s has invalid change proposal id %q", receipt, formatRecordKey(parts), id),
			})
		}
	}

	var status string
	statusValid := false
	if rawStatus, ok := rawFields["status"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "status",
			Message:    fmt.Sprintf("%s %s missing required field status", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["status"] {
		if err := json.Unmarshal(rawStatus, &status); err != nil || (status != "pending" && status != "committed" && status != "rejected") {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "status",
				Message:    fmt.Sprintf("%s %s has invalid change proposal status", receipt, formatRecordKey(parts)),
			})
		} else {
			statusValid = true
		}
	}

	if rawTitle, ok := rawFields["title"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "title",
			Message:    fmt.Sprintf("%s %s missing required field title", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["title"] {
		if iss := validateC6TextField(receipt, parts, "title", rawTitle, 160); iss != nil {
			issues = append(issues, *iss)
		}
	}

	if rawSummary, ok := rawFields["summary"]; ok && !nullField["summary"] {
		if iss := validateC6TextField(receipt, parts, "summary", rawSummary, 1024); iss != nil {
			issues = append(issues, *iss)
		}
	}

	if rawSrcDoc, ok := rawFields["sourceDocumentRefId"]; ok && !nullField["sourceDocumentRefId"] {
		var srcDoc string
		if err := json.Unmarshal(rawSrcDoc, &srcDoc); err != nil || !isValidC6DocumentID(srcDoc) {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "sourceDocumentRefId",
				Message:    fmt.Sprintf("%s %s has invalid sourceDocumentRefId", receipt, formatRecordKey(parts)),
			})
		}
	}

	if rawPropBy, ok := rawFields["proposedBy"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "proposedBy",
			Message:    fmt.Sprintf("%s %s missing required field proposedBy", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["proposedBy"] {
		if iss := validateC6TextField(receipt, parts, "proposedBy", rawPropBy, 128); iss != nil {
			issues = append(issues, *iss)
		}
	}

	var proposedTime time.Time
	proposedTimeOK := false
	if rawPropAt, ok := rawFields["proposedAt"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "proposedAt",
			Message:    fmt.Sprintf("%s %s missing required field proposedAt", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["proposedAt"] {
		t, iss := validateC6UTCInstant(receipt, parts, "proposedAt", rawPropAt)
		if iss != nil {
			issues = append(issues, *iss)
		} else {
			proposedTime = t
			proposedTimeOK = true
		}
	}

	if rawEffAt, ok := rawFields["effectiveAt"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "effectiveAt",
			Message:    fmt.Sprintf("%s %s missing required field effectiveAt", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["effectiveAt"] {
		if _, iss := validateC6CivilDate(receipt, parts, "effectiveAt", rawEffAt); iss != nil {
			issues = append(issues, *iss)
		}
	}

	var parsedOps []validatedC6ProposalOp
	if rawOps, ok := rawFields["operations"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "operations",
			Message:    fmt.Sprintf("%s %s missing required field operations", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["operations"] {
		var rawOpItems []json.RawMessage
		if err := json.Unmarshal(rawOps, &rawOpItems); err != nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "operations",
				Message:    fmt.Sprintf("%s %s field operations must be an array", receipt, formatRecordKey(parts)),
			})
		} else if len(rawOpItems) < 1 || len(rawOpItems) > 50 {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "operations",
				Message:    fmt.Sprintf("%s %s field operations must contain between 1 and 50 entries", receipt, formatRecordKey(parts)),
			})
		} else {
			parsedOps = make([]validatedC6ProposalOp, len(rawOpItems))
			for i, rawOp := range rawOpItems {
				opPrefix := fmt.Sprintf("operations[%d]", i)
				var opFields map[string]json.RawMessage
				if err := json.Unmarshal(rawOp, &opFields); err != nil || opFields == nil {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      opPrefix,
						Message:    fmt.Sprintf("%s %s field %s must be a JSON object", receipt, formatRecordKey(parts), opPrefix),
					})
					continue
				}
				opNull, opIssues := checkC6ObjectFields(receipt, parts, opPrefix, opFields, c6OperationAllowedFields)
				issues = append(issues, opIssues...)

				var opName, opDomain string
				opValid := false
				if rawOpName, hasOp := opFields["op"]; !hasOp {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      opPrefix + ".op",
						Message:    fmt.Sprintf("%s %s missing required field %s.op", receipt, formatRecordKey(parts), opPrefix),
					})
				} else if !opNull["op"] {
					if err := json.Unmarshal(rawOpName, &opName); err != nil {
						issues = append(issues, IntegrityIssue{
							Code:       "invalid_json",
							Collection: receipt,
							Key:        parts,
							Field:      opPrefix + ".op",
							Message:    fmt.Sprintf("%s %s field %s.op must be a string", receipt, formatRecordKey(parts), opPrefix),
						})
					} else if dom, supported := c6ChangeProposalOpDomains[opName]; !supported {
						issues = append(issues, IntegrityIssue{
							Code:       "invalid_json",
							Collection: receipt,
							Key:        parts,
							Field:      opPrefix + ".op",
							Message:    fmt.Sprintf("%s %s has unsupported %s.op %q", receipt, formatRecordKey(parts), opPrefix, opName),
						})
					} else {
						opDomain = dom
						opValid = true
					}
				}

				var refDomain string
				var refKP []string
				if rawRef, hasRef := opFields["targetRef"]; !hasRef {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      opPrefix + ".targetRef",
						Message:    fmt.Sprintf("%s %s missing required field %s.targetRef", receipt, formatRecordKey(parts), opPrefix),
					})
				} else if !opNull["targetRef"] {
					var refIssues []IntegrityIssue
					refDomain, refKP, refIssues = validateC6TargetRef(receipt, parts, opPrefix+".targetRef", opDomain, rawRef)
					issues = append(issues, refIssues...)
				}

				if rawOpEff, hasOpEff := opFields["effectiveAt"]; hasOpEff && !opNull["effectiveAt"] {
					if _, iss := validateC6CivilDate(receipt, parts, opPrefix+".effectiveAt", rawOpEff); iss != nil {
						issues = append(issues, *iss)
					}
				}

				isArchive := opValid && strings.HasPrefix(opName, "archive-")
				if rawExpRev, hasExpRev := opFields["expectedRevision"]; hasExpRev {
					if !opNull["expectedRevision"] {
						var revStr string
						if err := json.Unmarshal(rawExpRev, &revStr); err != nil {
							issues = append(issues, IntegrityIssue{
								Code:       "invalid_json",
								Collection: receipt,
								Key:        parts,
								Field:      opPrefix + ".expectedRevision",
								Message:    fmt.Sprintf("%s %s field %s.expectedRevision must be a canonical revision string", receipt, formatRecordKey(parts), opPrefix),
							})
						} else if _, err := ParseCanonicalRevision(revStr); err != nil {
							issues = append(issues, IntegrityIssue{
								Code:       "invalid_json",
								Collection: receipt,
								Key:        parts,
								Field:      opPrefix + ".expectedRevision",
								Message:    fmt.Sprintf("%s %s has invalid %s.expectedRevision: %v", receipt, formatRecordKey(parts), opPrefix, err),
							})
						}
					}
				} else if isArchive {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      opPrefix + ".expectedRevision",
						Message:    fmt.Sprintf("%s %s requires %s.expectedRevision for archive operation", receipt, formatRecordKey(parts), opPrefix),
					})
				}

				rawOpPayload, hasOpPayload := opFields["payload"]
				if isArchive {
					if hasOpPayload && !opNull["payload"] {
						issues = append(issues, IntegrityIssue{
							Code:       "invalid_json",
							Collection: receipt,
							Key:        parts,
							Field:      opPrefix + ".payload",
							Message:    fmt.Sprintf("%s %s must omit %s.payload for archive operation", receipt, formatRecordKey(parts), opPrefix),
						})
					}
				} else if opValid {
					if !hasOpPayload {
						issues = append(issues, IntegrityIssue{
							Code:       "invalid_json",
							Collection: receipt,
							Key:        parts,
							Field:      opPrefix + ".payload",
							Message:    fmt.Sprintf("%s %s missing required field %s.payload for save operation", receipt, formatRecordKey(parts), opPrefix),
						})
					} else if !opNull["payload"] {
						var obj map[string]json.RawMessage
						if err := json.Unmarshal(rawOpPayload, &obj); err != nil || obj == nil {
							issues = append(issues, IntegrityIssue{
								Code:       "invalid_json",
								Collection: receipt,
								Key:        parts,
								Field:      opPrefix + ".payload",
								Message:    fmt.Sprintf("%s %s field %s.payload must be a JSON object", receipt, formatRecordKey(parts), opPrefix),
							})
						}
					}
				}

				parsedOps[i] = validatedC6ProposalOp{op: opName, domain: refDomain, keyParts: refKP}
			}
		}
	}

	if !statusValid {
		return issues
	}

	forbidField := func(field, reason string) {
		if _, exists := rawFields[field]; exists && !nullField[field] {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      field,
				Message:    fmt.Sprintf("%s %s field %s %s", receipt, formatRecordKey(parts), field, reason),
			})
		}
	}

	switch status {
	case "pending":
		forbidField("approvedBy", "is only allowed when status is committed")
		forbidField("standingAuthId", "is only allowed when status is committed")
		forbidField("standingAuthRevision", "is only allowed when status is committed")
		forbidField("committedAt", "is only allowed when status is committed")
		forbidField("committedRevisions", "is only allowed when status is committed")
		forbidField("rejectedBy", "is only allowed when status is rejected")
		forbidField("rejectedAt", "is only allowed when status is rejected")
		forbidField("rejectionReason", "is only allowed when status is rejected")

	case "committed":
		forbidField("rejectedBy", "is only allowed when status is rejected")
		forbidField("rejectedAt", "is only allowed when status is rejected")
		forbidField("rejectionReason", "is only allowed when status is rejected")

		rawApp, hasApp := rawFields["approvedBy"]
		rawSAID, hasSAID := rawFields["standingAuthId"]
		rawSARev, hasSARev := rawFields["standingAuthRevision"]
		hasStandingAuth := (hasSAID && !nullField["standingAuthId"]) || (hasSARev && !nullField["standingAuthRevision"])
		if hasApp && !nullField["approvedBy"] && hasStandingAuth {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "standingAuthId",
				Message:    fmt.Sprintf("%s %s approvedBy and standingAuthId/standingAuthRevision are mutually exclusive", receipt, formatRecordKey(parts)),
			})
		} else if hasStandingAuth {
			if !hasSAID || nullField["standingAuthId"] {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      "standingAuthId",
					Message:    fmt.Sprintf("%s %s requires standingAuthId when standingAuthRevision is set", receipt, formatRecordKey(parts)),
				})
			} else {
				var saID string
				if err := json.Unmarshal(rawSAID, &saID); err != nil || !isValidC6RecordID(saID) {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      "standingAuthId",
						Message:    fmt.Sprintf("%s %s has invalid standingAuthId", receipt, formatRecordKey(parts)),
					})
				}
			}
			if !hasSARev || nullField["standingAuthRevision"] {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      "standingAuthRevision",
					Message:    fmt.Sprintf("%s %s requires standingAuthRevision when standingAuthId is set", receipt, formatRecordKey(parts)),
				})
			} else {
				var saRev string
				if err := json.Unmarshal(rawSARev, &saRev); err != nil {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      "standingAuthRevision",
						Message:    fmt.Sprintf("%s %s field standingAuthRevision must be a canonical revision string", receipt, formatRecordKey(parts)),
					})
				} else if _, err := ParseCanonicalRevision(saRev); err != nil {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      "standingAuthRevision",
						Message:    fmt.Sprintf("%s %s has invalid standingAuthRevision: %v", receipt, formatRecordKey(parts), err),
					})
				}
			}
		} else if !hasApp {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "approvedBy",
				Message:    fmt.Sprintf("%s %s requires approvedBy or standingAuthId/standingAuthRevision when status is committed", receipt, formatRecordKey(parts)),
			})
		} else if !nullField["approvedBy"] {
			_, appIssues := validateC6ApprovedBy(receipt, parts, "approvedBy", rawApp, 1, 10)
			issues = append(issues, appIssues...)
		}

		if rawCommAt, ok := rawFields["committedAt"]; !ok {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "committedAt",
				Message:    fmt.Sprintf("%s %s requires committedAt when status is committed", receipt, formatRecordKey(parts)),
			})
		} else if !nullField["committedAt"] {
			ct, iss := validateC6UTCInstant(receipt, parts, "committedAt", rawCommAt)
			if iss != nil {
				issues = append(issues, *iss)
			} else if proposedTimeOK && ct.Before(proposedTime) {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      "committedAt",
					Message:    fmt.Sprintf("%s %s committedAt must not precede proposedAt", receipt, formatRecordKey(parts)),
				})
			}
		}

		if rawRevs, ok := rawFields["committedRevisions"]; !ok {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "committedRevisions",
				Message:    fmt.Sprintf("%s %s requires committedRevisions when status is committed", receipt, formatRecordKey(parts)),
			})
		} else if !nullField["committedRevisions"] {
			var revItems []json.RawMessage
			if err := json.Unmarshal(rawRevs, &revItems); err != nil {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      "committedRevisions",
					Message:    fmt.Sprintf("%s %s field committedRevisions must be an array", receipt, formatRecordKey(parts)),
				})
			} else if len(parsedOps) > 0 && len(revItems) != len(parsedOps) {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      "committedRevisions",
					Message:    fmt.Sprintf("%s %s committedRevisions length (%d) must match operations length (%d)", receipt, formatRecordKey(parts), len(revItems), len(parsedOps)),
				})
			} else if len(revItems) == 0 {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      "committedRevisions",
					Message:    fmt.Sprintf("%s %s committedRevisions must be non-empty when committed", receipt, formatRecordKey(parts)),
				})
			} else {
				for i, revItem := range revItems {
					revPrefix := fmt.Sprintf("committedRevisions[%d]", i)
					var rf map[string]json.RawMessage
					if err := json.Unmarshal(revItem, &rf); err != nil || rf == nil {
						issues = append(issues, IntegrityIssue{
							Code:       "invalid_json",
							Collection: receipt,
							Key:        parts,
							Field:      revPrefix,
							Message:    fmt.Sprintf("%s %s field %s must be a JSON object", receipt, formatRecordKey(parts), revPrefix),
						})
						continue
					}
					rfNull, rfIssues := checkC6ObjectFields(receipt, parts, revPrefix, rf, c6CommittedRevAllowedFields)
					issues = append(issues, rfIssues...)

					if rawIdx, hasIdx := rf["index"]; !hasIdx {
						issues = append(issues, IntegrityIssue{
							Code:       "invalid_json",
							Collection: receipt,
							Key:        parts,
							Field:      revPrefix + ".index",
							Message:    fmt.Sprintf("%s %s missing required field %s.index", receipt, formatRecordKey(parts), revPrefix),
						})
					} else if !rfNull["index"] {
						idxVal, err := parseExactNonNegativeInt64(rawIdx)
						if err != nil || idxVal != int64(i) {
							issues = append(issues, IntegrityIssue{
								Code:       "invalid_json",
								Collection: receipt,
								Key:        parts,
								Field:      revPrefix + ".index",
								Message:    fmt.Sprintf("%s %s field %s.index must equal %d", receipt, formatRecordKey(parts), revPrefix, i),
							})
						}
					}

					var revOp, revOpDom string
					revOpValid := false
					if rawOp, hasOp := rf["op"]; !hasOp {
						issues = append(issues, IntegrityIssue{
							Code:       "invalid_json",
							Collection: receipt,
							Key:        parts,
							Field:      revPrefix + ".op",
							Message:    fmt.Sprintf("%s %s missing required field %s.op", receipt, formatRecordKey(parts), revPrefix),
						})
					} else if !rfNull["op"] {
						if err := json.Unmarshal(rawOp, &revOp); err != nil {
							issues = append(issues, IntegrityIssue{
								Code:       "invalid_json",
								Collection: receipt,
								Key:        parts,
								Field:      revPrefix + ".op",
								Message:    fmt.Sprintf("%s %s field %s.op must be a string", receipt, formatRecordKey(parts), revPrefix),
							})
						} else if dom, ok := c6ChangeProposalOpDomains[revOp]; !ok {
							issues = append(issues, IntegrityIssue{
								Code:       "invalid_json",
								Collection: receipt,
								Key:        parts,
								Field:      revPrefix + ".op",
								Message:    fmt.Sprintf("%s %s has unsupported %s.op %q", receipt, formatRecordKey(parts), revPrefix, revOp),
							})
						} else {
							revOpDom = dom
							revOpValid = true
							if i < len(parsedOps) && parsedOps[i].op != "" && revOp != parsedOps[i].op {
								issues = append(issues, IntegrityIssue{
									Code:       "invalid_json",
									Collection: receipt,
									Key:        parts,
									Field:      revPrefix + ".op",
									Message:    fmt.Sprintf("%s %s field %s.op %q does not match operations[%d].op %q", receipt, formatRecordKey(parts), revPrefix, revOp, i, parsedOps[i].op),
								})
							}
						}
					}

					if rawRef, hasRef := rf["targetRef"]; !hasRef {
						issues = append(issues, IntegrityIssue{
							Code:       "invalid_json",
							Collection: receipt,
							Key:        parts,
							Field:      revPrefix + ".targetRef",
							Message:    fmt.Sprintf("%s %s missing required field %s.targetRef", receipt, formatRecordKey(parts), revPrefix),
						})
					} else if !rfNull["targetRef"] {
						rDom, rKP, rIssues := validateC6TargetRef(receipt, parts, revPrefix+".targetRef", revOpDom, rawRef)
						issues = append(issues, rIssues...)
						if i < len(parsedOps) && parsedOps[i].domain != "" && len(parsedOps[i].keyParts) > 0 &&
							(rDom != parsedOps[i].domain || !slices.Equal(rKP, parsedOps[i].keyParts)) {
							issues = append(issues, IntegrityIssue{
								Code:       "invalid_json",
								Collection: receipt,
								Key:        parts,
								Field:      revPrefix + ".targetRef",
								Message:    fmt.Sprintf("%s %s field %s.targetRef does not match operations[%d].targetRef", receipt, formatRecordKey(parts), revPrefix, i),
							})
						}
					}

					if rawRevStr, hasRev := rf["revision"]; !hasRev {
						issues = append(issues, IntegrityIssue{
							Code:       "invalid_json",
							Collection: receipt,
							Key:        parts,
							Field:      revPrefix + ".revision",
							Message:    fmt.Sprintf("%s %s missing required field %s.revision", receipt, formatRecordKey(parts), revPrefix),
						})
					} else if !rfNull["revision"] {
						var revStr string
						if err := json.Unmarshal(rawRevStr, &revStr); err != nil {
							issues = append(issues, IntegrityIssue{
								Code:       "invalid_json",
								Collection: receipt,
								Key:        parts,
								Field:      revPrefix + ".revision",
								Message:    fmt.Sprintf("%s %s field %s.revision must be a string", receipt, formatRecordKey(parts), revPrefix),
							})
						} else if _, err := ParseCanonicalRevision(revStr); err != nil {
							issues = append(issues, IntegrityIssue{
								Code:       "invalid_json",
								Collection: receipt,
								Key:        parts,
								Field:      revPrefix + ".revision",
								Message:    fmt.Sprintf("%s %s has invalid %s.revision: %v", receipt, formatRecordKey(parts), revPrefix, err),
							})
						}
					}

					if rawSt, hasSt := rf["status"]; !hasSt {
						issues = append(issues, IntegrityIssue{
							Code:       "invalid_json",
							Collection: receipt,
							Key:        parts,
							Field:      revPrefix + ".status",
							Message:    fmt.Sprintf("%s %s missing required field %s.status", receipt, formatRecordKey(parts), revPrefix),
						})
					} else if !rfNull["status"] {
						var st string
						if err := json.Unmarshal(rawSt, &st); err != nil || (st != string(EnvelopeStatusActive) && st != string(EnvelopeStatusTombstoned)) {
							issues = append(issues, IntegrityIssue{
								Code:       "invalid_json",
								Collection: receipt,
								Key:        parts,
								Field:      revPrefix + ".status",
								Message:    fmt.Sprintf("%s %s has invalid %s.status", receipt, formatRecordKey(parts), revPrefix),
							})
						} else if revOpValid {
							wantStatus := string(EnvelopeStatusActive)
							if strings.HasPrefix(revOp, "archive-") {
								wantStatus = string(EnvelopeStatusTombstoned)
							}
							if st != wantStatus {
								issues = append(issues, IntegrityIssue{
									Code:       "invalid_json",
									Collection: receipt,
									Key:        parts,
									Field:      revPrefix + ".status",
									Message:    fmt.Sprintf("%s %s field %s.status must be %q for op %q", receipt, formatRecordKey(parts), revPrefix, wantStatus, revOp),
								})
							}
						}
					}

					if rawEff, hasEff := rf["effectiveAt"]; !hasEff {
						issues = append(issues, IntegrityIssue{
							Code:       "invalid_json",
							Collection: receipt,
							Key:        parts,
							Field:      revPrefix + ".effectiveAt",
							Message:    fmt.Sprintf("%s %s missing required field %s.effectiveAt", receipt, formatRecordKey(parts), revPrefix),
						})
					} else if !rfNull["effectiveAt"] {
						if _, iss := validateC6CivilDate(receipt, parts, revPrefix+".effectiveAt", rawEff); iss != nil {
							issues = append(issues, *iss)
						}
					}

					if rawRec, hasRec := rf["recordedAt"]; !hasRec {
						issues = append(issues, IntegrityIssue{
							Code:       "invalid_json",
							Collection: receipt,
							Key:        parts,
							Field:      revPrefix + ".recordedAt",
							Message:    fmt.Sprintf("%s %s missing required field %s.recordedAt", receipt, formatRecordKey(parts), revPrefix),
						})
					} else if !rfNull["recordedAt"] {
						if _, iss := validateC6UTCInstant(receipt, parts, revPrefix+".recordedAt", rawRec); iss != nil {
							issues = append(issues, *iss)
						}
					}
				}
			}
		}

	case "rejected":
		forbidField("approvedBy", "is only allowed when status is committed")
		forbidField("standingAuthId", "is only allowed when status is committed")
		forbidField("standingAuthRevision", "is only allowed when status is committed")
		forbidField("committedAt", "is only allowed when status is committed")
		forbidField("committedRevisions", "is only allowed when status is committed")

		if rawRejBy, ok := rawFields["rejectedBy"]; !ok {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "rejectedBy",
				Message:    fmt.Sprintf("%s %s requires rejectedBy when status is rejected", receipt, formatRecordKey(parts)),
			})
		} else if !nullField["rejectedBy"] {
			if iss := validateC6TextField(receipt, parts, "rejectedBy", rawRejBy, 128); iss != nil {
				issues = append(issues, *iss)
			}
		}

		if rawRejAt, ok := rawFields["rejectedAt"]; !ok {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "rejectedAt",
				Message:    fmt.Sprintf("%s %s requires rejectedAt when status is rejected", receipt, formatRecordKey(parts)),
			})
		} else if !nullField["rejectedAt"] {
			rt, iss := validateC6UTCInstant(receipt, parts, "rejectedAt", rawRejAt)
			if iss != nil {
				issues = append(issues, *iss)
			} else if proposedTimeOK && rt.Before(proposedTime) {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      "rejectedAt",
					Message:    fmt.Sprintf("%s %s rejectedAt must not precede proposedAt", receipt, formatRecordKey(parts)),
				})
			}
		}

		if rawReason, ok := rawFields["rejectionReason"]; ok && !nullField["rejectionReason"] {
			if iss := validateC6TextField(receipt, parts, "rejectionReason", rawReason, 512); iss != nil {
				issues = append(issues, *iss)
			}
		}
	}

	return issues
}

func validateC6VerificationRule(receipt string, parts []string, rawRule json.RawMessage) []IntegrityIssue {
	const prefix = "verificationRule"
	var rf map[string]json.RawMessage
	if err := json.Unmarshal(rawRule, &rf); err != nil || rf == nil {
		return []IntegrityIssue{{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      prefix,
			Message:    fmt.Sprintf("%s %s field %s must be a JSON object", receipt, formatRecordKey(parts), prefix),
		}}
	}
	nullField, issues := checkC6ObjectFields(receipt, parts, prefix, rf, c6VerificationRuleAllowedFields)

	var kind string
	kindValid := false
	if rawKind, ok := rf["kind"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      prefix + ".kind",
			Message:    fmt.Sprintf("%s %s missing required field %s.kind", receipt, formatRecordKey(parts), prefix),
		})
	} else if !nullField["kind"] {
		if err := json.Unmarshal(rawKind, &kind); err != nil ||
			(kind != "bank_posting" && kind != "brokerage_flow" && kind != "brokerage_trade" && kind != "paycheck_actuals") {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      prefix + ".kind",
				Message:    fmt.Sprintf("%s %s has invalid %s.kind", receipt, formatRecordKey(parts), prefix),
			})
		} else {
			kindValid = true
		}
	}

	var winStart, winEnd string
	winStartOK, winEndOK := false, false
	if rawWS, ok := rf["windowStart"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      prefix + ".windowStart",
			Message:    fmt.Sprintf("%s %s missing required field %s.windowStart", receipt, formatRecordKey(parts), prefix),
		})
	} else if !nullField["windowStart"] {
		if d, iss := validateC6CivilDate(receipt, parts, prefix+".windowStart", rawWS); iss != nil {
			issues = append(issues, *iss)
		} else {
			winStart = d
			winStartOK = true
		}
	}
	if rawWE, ok := rf["windowEnd"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      prefix + ".windowEnd",
			Message:    fmt.Sprintf("%s %s missing required field %s.windowEnd", receipt, formatRecordKey(parts), prefix),
		})
	} else if !nullField["windowEnd"] {
		if d, iss := validateC6CivilDate(receipt, parts, prefix+".windowEnd", rawWE); iss != nil {
			issues = append(issues, *iss)
		} else {
			winEnd = d
			winEndOK = true
		}
	}
	if winStartOK && winEndOK && winEnd < winStart {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      prefix + ".windowEnd",
			Message:    fmt.Sprintf("%s %s field %s.windowEnd must be on or after windowStart", receipt, formatRecordKey(parts), prefix),
		})
	}

	var expCents int64
	expOK := false
	if rawExp, ok := rf["expectedAmount"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      prefix + ".expectedAmount",
			Message:    fmt.Sprintf("%s %s missing required field %s.expectedAmount", receipt, formatRecordKey(parts), prefix),
		})
	} else if !nullField["expectedAmount"] {
		c, err := parseStoredNonNegativeUSD(rawExp, math.MaxInt64)
		if err != nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      prefix + ".expectedAmount",
				Message:    fmt.Sprintf("%s %s has invalid %s.expectedAmount: %v", receipt, formatRecordKey(parts), prefix, err),
			})
		} else if kindValid && kind != "paycheck_actuals" && c <= 0 {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      prefix + ".expectedAmount",
				Message:    fmt.Sprintf("%s %s field %s.expectedAmount must be strictly greater than $0.00", receipt, formatRecordKey(parts), prefix),
			})
		} else {
			expCents = c
			expOK = true
		}
	}

	if rawTol, ok := rf["tolerance"]; ok && !nullField["tolerance"] {
		tolCents, err := parseStoredNonNegativeUSD(rawTol, math.MaxInt64)
		if err != nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      prefix + ".tolerance",
				Message:    fmt.Sprintf("%s %s has invalid %s.tolerance: %v", receipt, formatRecordKey(parts), prefix, err),
			})
		} else if expOK {
			if (expCents > 0 && tolCents >= expCents) || tolCents > math.MaxInt64-expCents {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      prefix + ".tolerance",
					Message:    fmt.Sprintf("%s %s field %s.tolerance out of bounds relative to expectedAmount", receipt, formatRecordKey(parts), prefix),
				})
			}
		}
	}

	if rawMM, ok := rf["matchMode"]; ok && !nullField["matchMode"] {
		var mm string
		if err := json.Unmarshal(rawMM, &mm); err != nil || (mm != "single" && mm != "aggregate") {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      prefix + ".matchMode",
				Message:    fmt.Sprintf("%s %s has invalid %s.matchMode", receipt, formatRecordKey(parts), prefix),
			})
		} else if kindValid && kind == "paycheck_actuals" && mm != "single" {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      prefix + ".matchMode",
				Message:    fmt.Sprintf("%s %s field %s.matchMode must be single for paycheck_actuals", receipt, formatRecordKey(parts), prefix),
			})
		}
	}

	if rawAE, ok := rf["allowExceed"]; ok && !nullField["allowExceed"] {
		var ae bool
		if err := json.Unmarshal(rawAE, &ae); err != nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      prefix + ".allowExceed",
				Message:    fmt.Sprintf("%s %s field %s.allowExceed must be a boolean", receipt, formatRecordKey(parts), prefix),
			})
		}
	}

	if !kindValid {
		return issues
	}

	forbidRuleFields := func(names ...string) {
		for _, f := range names {
			if _, exists := rf[f]; exists && !nullField[f] {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      prefix + "." + f,
					Message:    fmt.Sprintf("%s %s field %s.%s is not allowed for %s rules", receipt, formatRecordKey(parts), prefix, f, kind),
				})
			}
		}
	}
	checkSelectorID := func(f string) {
		raw, ok := rf[f]
		if !ok || nullField[f] {
			return
		}
		var v string
		if err := json.Unmarshal(raw, &v); err != nil || !isValidC6DocumentID(v) || len(v) > 128 {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      prefix + "." + f,
				Message:    fmt.Sprintf("%s %s has invalid %s.%s", receipt, formatRecordKey(parts), prefix, f),
			})
		}
	}

	switch kind {
	case "bank_posting":
		forbidRuleFields("fromAccount", "toAccount", "accountId", "side", "symbol", "earnerId", "metric")
		if rawDir, ok := rf["direction"]; !ok {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      prefix + ".direction",
				Message:    fmt.Sprintf("%s %s missing required field %s.direction", receipt, formatRecordKey(parts), prefix),
			})
		} else if !nullField["direction"] {
			var dir string
			if err := json.Unmarshal(rawDir, &dir); err != nil || (dir != "outflow" && dir != "inflow" && dir != "any") {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      prefix + ".direction",
					Message:    fmt.Sprintf("%s %s has invalid %s.direction", receipt, formatRecordKey(parts), prefix),
				})
			}
		}
		checkSelectorID("destination")
		checkSelectorID("category")
		if rawPayee, ok := rf["payeeContains"]; ok && !nullField["payeeContains"] {
			if iss := validateC6TextField(receipt, parts, prefix+".payeeContains", rawPayee, 128); iss != nil {
				issues = append(issues, *iss)
			}
		}

	case "brokerage_flow":
		forbidRuleFields("direction", "destination", "payeeContains", "category", "accountId", "side", "symbol", "earnerId", "metric")
		_, hasFrom := rf["fromAccount"]
		_, hasTo := rf["toAccount"]
		if !hasFrom && !hasTo {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      prefix + ".fromAccount",
				Message:    fmt.Sprintf("%s %s brokerage_flow rule requires at least one of fromAccount or toAccount", receipt, formatRecordKey(parts)),
			})
		}
		checkSelectorID("fromAccount")
		checkSelectorID("toAccount")

	case "brokerage_trade":
		forbidRuleFields("direction", "destination", "payeeContains", "category", "fromAccount", "toAccount", "earnerId", "metric")
		if _, ok := rf["accountId"]; !ok {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      prefix + ".accountId",
				Message:    fmt.Sprintf("%s %s missing required field %s.accountId", receipt, formatRecordKey(parts), prefix),
			})
		} else {
			checkSelectorID("accountId")
		}
		if rawSide, ok := rf["side"]; !ok {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      prefix + ".side",
				Message:    fmt.Sprintf("%s %s missing required field %s.side", receipt, formatRecordKey(parts), prefix),
			})
		} else if !nullField["side"] {
			var side string
			if err := json.Unmarshal(rawSide, &side); err != nil || (side != "buy" && side != "sell") {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      prefix + ".side",
					Message:    fmt.Sprintf("%s %s has invalid %s.side", receipt, formatRecordKey(parts), prefix),
				})
			}
		}
		if rawSym, ok := rf["symbol"]; !ok {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      prefix + ".symbol",
				Message:    fmt.Sprintf("%s %s missing required field %s.symbol", receipt, formatRecordKey(parts), prefix),
			})
		} else if !nullField["symbol"] {
			var sym string
			if err := json.Unmarshal(rawSym, &sym); err != nil || !isValidC6TickerSymbol(sym) {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      prefix + ".symbol",
					Message:    fmt.Sprintf("%s %s has invalid %s.symbol", receipt, formatRecordKey(parts), prefix),
				})
			}
		}

	case "paycheck_actuals":
		forbidRuleFields("direction", "destination", "payeeContains", "category", "fromAccount", "toAccount", "accountId", "side", "symbol")
		if _, ok := rf["earnerId"]; !ok {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      prefix + ".earnerId",
				Message:    fmt.Sprintf("%s %s missing required field %s.earnerId", receipt, formatRecordKey(parts), prefix),
			})
		} else {
			checkSelectorID("earnerId")
		}
		if rawMetric, ok := rf["metric"]; !ok {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      prefix + ".metric",
				Message:    fmt.Sprintf("%s %s missing required field %s.metric", receipt, formatRecordKey(parts), prefix),
			})
		} else if !nullField["metric"] {
			var metric string
			if err := json.Unmarshal(rawMetric, &metric); err != nil {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      prefix + ".metric",
					Message:    fmt.Sprintf("%s %s field %s.metric must be a string", receipt, formatRecordKey(parts), prefix),
				})
			} else {
				switch metric {
				case "federal_withholding_per_paycheck", "k401_employee_per_paycheck", "hsa_employee_per_paycheck",
					"ytd_federal_withholding", "ytd_k401_employee", "ytd_hsa_employee":
				default:
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      prefix + ".metric",
						Message:    fmt.Sprintf("%s %s has invalid %s.metric %q", receipt, formatRecordKey(parts), prefix, metric),
					})
				}
			}
		}
	}

	return issues
}

func validateDecisionRecordPayload(receipt string, parts []string, rawPayload []byte) []IntegrityIssue {
	var rawFields map[string]json.RawMessage
	if err := json.Unmarshal(rawPayload, &rawFields); err != nil || rawFields == nil {
		return []IntegrityIssue{{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "envelope_json",
			Message:    fmt.Sprintf("invalid %s payload at %s: payload must be a JSON object", receipt, formatRecordKey(parts)),
		}}
	}
	nullField, issues := checkC6ObjectFields(receipt, parts, "", rawFields, c6DecisionRecordAllowedFields)

	if rawID, ok := rawFields["id"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "id",
			Message:    fmt.Sprintf("%s %s missing required field id", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["id"] {
		var id string
		if err := json.Unmarshal(rawID, &id); err != nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "id",
				Message:    fmt.Sprintf("%s %s field id must be a string", receipt, formatRecordKey(parts)),
			})
		} else if id != parts[0] {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "id",
				Message:    fmt.Sprintf("%s %s payload id %q does not match key %q", receipt, formatRecordKey(parts), id, parts[0]),
			})
		} else if !isValidC6RecordID(id) {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "id",
				Message:    fmt.Sprintf("%s %s has invalid decision record id %q", receipt, formatRecordKey(parts), id),
			})
		}
	}

	if rawTitle, ok := rawFields["title"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "title",
			Message:    fmt.Sprintf("%s %s missing required field title", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["title"] {
		if iss := validateC6TextField(receipt, parts, "title", rawTitle, 160); iss != nil {
			issues = append(issues, *iss)
		}
	}

	var status string
	statusValid := false
	if rawStatus, ok := rawFields["status"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "status",
			Message:    fmt.Sprintf("%s %s missing required field status", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["status"] {
		if err := json.Unmarshal(rawStatus, &status); err != nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "status",
				Message:    fmt.Sprintf("%s %s field status must be a string", receipt, formatRecordKey(parts)),
			})
		} else {
			switch status {
			case "proposed", "approved", "deferred", "rejected", "executed", "verified":
				statusValid = true
			default:
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      "status",
					Message:    fmt.Sprintf("%s %s has invalid decision status %q", receipt, formatRecordKey(parts), status),
				})
			}
		}
	}

	if rawCat, ok := rawFields["category"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "category",
			Message:    fmt.Sprintf("%s %s missing required field category", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["category"] {
		var cat string
		if err := json.Unmarshal(rawCat, &cat); err != nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "category",
				Message:    fmt.Sprintf("%s %s field category must be a string", receipt, formatRecordKey(parts)),
			})
		} else {
			switch cat {
			case "cash_reserve", "investing", "rebalancing", "tax", "retirement",
				"debt", "real_estate", "insurance", "estate", "education",
				"healthcare", "budget", "other":
			default:
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      "category",
					Message:    fmt.Sprintf("%s %s has invalid decision category %q", receipt, formatRecordKey(parts), cat),
				})
			}
		}
	}

	if rawDigest, ok := rawFields["snapshotDigest"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "snapshotDigest",
			Message:    fmt.Sprintf("%s %s missing required field snapshotDigest", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["snapshotDigest"] {
		var digest string
		if err := json.Unmarshal(rawDigest, &digest); err != nil || !isLowerHex64(digest) {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "snapshotDigest",
				Message:    fmt.Sprintf("%s %s has invalid snapshotDigest", receipt, formatRecordKey(parts)),
			})
		}
	}

	if rawReceipt, ok := rawFields["receiptId"]; ok && !nullField["receiptId"] {
		var rid string
		if err := json.Unmarshal(rawReceipt, &rid); err != nil || !isValidC6DocumentID(rid) || len(rid) > 128 {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "receiptId",
				Message:    fmt.Sprintf("%s %s has invalid receiptId", receipt, formatRecordKey(parts)),
			})
		}
	}

	if rawSummary, ok := rawFields["summary"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "summary",
			Message:    fmt.Sprintf("%s %s missing required field summary", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["summary"] {
		if iss := validateC6TextField(receipt, parts, "summary", rawSummary, 1024); iss != nil {
			issues = append(issues, *iss)
		}
	}

	if rawRationale, ok := rawFields["rationale"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "rationale",
			Message:    fmt.Sprintf("%s %s missing required field rationale", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["rationale"] {
		if iss := validateC6TextField(receipt, parts, "rationale", rawRationale, 4096); iss != nil {
			issues = append(issues, *iss)
		}
	}

	if rawAlts, ok := rawFields["alternatives"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "alternatives",
			Message:    fmt.Sprintf("%s %s missing required field alternatives", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["alternatives"] {
		var altItems []json.RawMessage
		if err := json.Unmarshal(rawAlts, &altItems); err != nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "alternatives",
				Message:    fmt.Sprintf("%s %s field alternatives must be an array", receipt, formatRecordKey(parts)),
			})
		} else if len(altItems) > 10 {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "alternatives",
				Message:    fmt.Sprintf("%s %s field alternatives exceeds maximum of 10 entries", receipt, formatRecordKey(parts)),
			})
		} else {
			for i, altRaw := range altItems {
				altPrefix := fmt.Sprintf("alternatives[%d]", i)
				var af map[string]json.RawMessage
				if err := json.Unmarshal(altRaw, &af); err != nil || af == nil {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      altPrefix,
						Message:    fmt.Sprintf("%s %s field %s must be a JSON object", receipt, formatRecordKey(parts), altPrefix),
					})
					continue
				}
				afNull, afIssues := checkC6ObjectFields(receipt, parts, altPrefix, af, c6DecisionAlternativeAllowedFields)
				issues = append(issues, afIssues...)
				if rawAT, hasAT := af["title"]; !hasAT {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      altPrefix + ".title",
						Message:    fmt.Sprintf("%s %s missing required field %s.title", receipt, formatRecordKey(parts), altPrefix),
					})
				} else if !afNull["title"] {
					if iss := validateC6TextField(receipt, parts, altPrefix+".title", rawAT, 160); iss != nil {
						issues = append(issues, *iss)
					}
				}
				if rawAS, hasAS := af["summary"]; !hasAS {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      altPrefix + ".summary",
						Message:    fmt.Sprintf("%s %s missing required field %s.summary", receipt, formatRecordKey(parts), altPrefix),
					})
				} else if !afNull["summary"] {
					if iss := validateC6TextField(receipt, parts, altPrefix+".summary", rawAS, 1024); iss != nil {
						issues = append(issues, *iss)
					}
				}
				if rawRR, hasRR := af["rejectedReason"]; hasRR && !afNull["rejectedReason"] {
					if iss := validateC6TextField(receipt, parts, altPrefix+".rejectedReason", rawRR, 1024); iss != nil {
						issues = append(issues, *iss)
					}
				}
			}
		}
	}

	approvedCount := 0
	approvedPresent := false
	if rawApp, ok := rawFields["approvedBy"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "approvedBy",
			Message:    fmt.Sprintf("%s %s missing required field approvedBy", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["approvedBy"] {
		approvedPresent = true
		app, appIssues := validateC6ApprovedBy(receipt, parts, "approvedBy", rawApp, 0, 10)
		issues = append(issues, appIssues...)
		approvedCount = len(app)
	}

	var decidedAt string
	decidedAtOK := false
	if rawDecAt, ok := rawFields["decidedAt"]; ok && !nullField["decidedAt"] {
		d, iss := validateC6CivilDate(receipt, parts, "decidedAt", rawDecAt)
		if iss != nil {
			issues = append(issues, *iss)
		} else {
			decidedAt = d
			decidedAtOK = true
		}
	}

	if statusValid {
		switch status {
		case "approved", "executed", "verified":
			if approvedPresent && approvedCount == 0 {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      "approvedBy",
					Message:    fmt.Sprintf("%s %s requires non-empty approvedBy when status is %s", receipt, formatRecordKey(parts), status),
				})
			}
			if _, hasDec := rawFields["decidedAt"]; !hasDec {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      "decidedAt",
					Message:    fmt.Sprintf("%s %s requires decidedAt when status is %s", receipt, formatRecordKey(parts), status),
				})
			}
		case "deferred", "rejected":
			if _, hasDec := rawFields["decidedAt"]; !hasDec {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      "decidedAt",
					Message:    fmt.Sprintf("%s %s requires decidedAt when status is %s", receipt, formatRecordKey(parts), status),
				})
			}
		}

		if status == "verified" {
			if rawVerAt, ok := rawFields["verifiedAt"]; !ok {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      "verifiedAt",
					Message:    fmt.Sprintf("%s %s requires verifiedAt when status is verified", receipt, formatRecordKey(parts)),
				})
			} else if !nullField["verifiedAt"] {
				verAt, iss := validateC6CivilDate(receipt, parts, "verifiedAt", rawVerAt)
				if iss != nil {
					issues = append(issues, *iss)
				} else if decidedAtOK && verAt < decidedAt {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      "verifiedAt",
						Message:    fmt.Sprintf("%s %s verifiedAt must be on or after decidedAt", receipt, formatRecordKey(parts)),
					})
				}
			}
		} else if _, hasVer := rawFields["verifiedAt"]; hasVer && !nullField["verifiedAt"] {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "verifiedAt",
				Message:    fmt.Sprintf("%s %s verifiedAt is only allowed when status is verified", receipt, formatRecordKey(parts)),
			})
		}
	}

	if rawRule, ok := rawFields["verificationRule"]; ok && !nullField["verificationRule"] {
		issues = append(issues, validateC6VerificationRule(receipt, parts, rawRule)...)
	}

	return issues
}

func validateExceptionStatePayload(receipt string, parts []string, rawPayload []byte) []IntegrityIssue {
	var rawFields map[string]json.RawMessage
	if err := json.Unmarshal(rawPayload, &rawFields); err != nil || rawFields == nil {
		return []IntegrityIssue{{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "envelope_json",
			Message:    fmt.Sprintf("invalid %s payload at %s: payload must be a JSON object", receipt, formatRecordKey(parts)),
		}}
	}
	nullField, issues := checkC6ObjectFields(receipt, parts, "", rawFields, c6ExceptionStateAllowedFields)

	if rawFP, ok := rawFields["fingerprint"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "fingerprint",
			Message:    fmt.Sprintf("%s %s missing required field fingerprint", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["fingerprint"] {
		var fp string
		if err := json.Unmarshal(rawFP, &fp); err != nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "fingerprint",
				Message:    fmt.Sprintf("%s %s field fingerprint must be a string", receipt, formatRecordKey(parts)),
			})
		} else if fp != parts[0] {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "fingerprint",
				Message:    fmt.Sprintf("%s %s payload fingerprint %q does not match key %q", receipt, formatRecordKey(parts), fp, parts[0]),
			})
		} else if !isValidC6ExceptionFingerprint(fp) {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "fingerprint",
				Message:    fmt.Sprintf("%s %s has invalid exception fingerprint %q", receipt, formatRecordKey(parts), fp),
			})
		}
	}

	var status string
	statusValid := false
	if rawStatus, ok := rawFields["status"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "status",
			Message:    fmt.Sprintf("%s %s missing required field status", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["status"] {
		if err := json.Unmarshal(rawStatus, &status); err != nil ||
			(status != "open" && status != "acknowledged" && status != "snoozed" && status != "resolved") {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "status",
				Message:    fmt.Sprintf("%s %s has invalid exception status", receipt, formatRecordKey(parts)),
			})
		} else {
			statusValid = true
		}
	}

	if statusValid {
		if status == "snoozed" {
			if rawSnooze, ok := rawFields["snoozedUntil"]; !ok {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      "snoozedUntil",
					Message:    fmt.Sprintf("%s %s requires snoozedUntil when status is snoozed", receipt, formatRecordKey(parts)),
				})
			} else if !nullField["snoozedUntil"] {
				if _, iss := validateC6CivilDate(receipt, parts, "snoozedUntil", rawSnooze); iss != nil {
					issues = append(issues, *iss)
				}
			}
		} else if _, hasSnooze := rawFields["snoozedUntil"]; hasSnooze && !nullField["snoozedUntil"] {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "snoozedUntil",
				Message:    fmt.Sprintf("%s %s snoozedUntil is only allowed when status is snoozed", receipt, formatRecordKey(parts)),
			})
		}
	}

	if rawNote, ok := rawFields["note"]; ok && !nullField["note"] {
		if iss := validateC6TextField(receipt, parts, "note", rawNote, 512); iss != nil {
			issues = append(issues, *iss)
		}
	}

	if rawUpdatedBy, ok := rawFields["updatedBy"]; ok && !nullField["updatedBy"] {
		var updatedBy string
		if err := json.Unmarshal(rawUpdatedBy, &updatedBy); err != nil || !isValidC6DocumentID(updatedBy) || len(updatedBy) > 128 {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "updatedBy",
				Message:    fmt.Sprintf("%s %s has invalid updatedBy", receipt, formatRecordKey(parts)),
			})
		}
	}

	if rawFinancial, ok := rawFields["financial"]; ok && !nullField["financial"] {
		issues = append(issues, validateC6FinancialExceptionDetail(receipt, parts, statusValid, status, rawFinancial)...)
	}

	return issues
}

func isValidC6FinancialExceptionCategory(category string) bool {
	switch category {
	case "unreconciled_balance",
		"missing_sync_coverage",
		"stale_sync_coverage",
		"awaiting_settlement",
		"awaiting_sync",
		"ambiguous_transfer",
		"unmatched_transfer_leg",
		"payroll_mismatch",
		"position_mismatch",
		"loan_payment_discrepancy",
		"budget_unreconciled",
		"merchant_rule_conflict",
		"unsupported_domain":
		return true
	default:
		return false
	}
}

func validateC6FinancialExceptionDetail(
	receipt string,
	parts []string,
	statusValid bool,
	status string,
	rawFinancial json.RawMessage,
) []IntegrityIssue {
	var ff map[string]json.RawMessage
	if err := json.Unmarshal(rawFinancial, &ff); err != nil || ff == nil {
		return []IntegrityIssue{{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "financial",
			Message:    fmt.Sprintf("%s %s field financial must be a JSON object", receipt, formatRecordKey(parts)),
		}}
	}
	ffNull, issues := checkC6ObjectFields(receipt, parts, "financial", ff, c6FinancialExceptionDetailAllowedFields)

	if rawCat, ok := ff["category"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "financial.category",
			Message:    fmt.Sprintf("%s %s missing required field financial.category", receipt, formatRecordKey(parts)),
		})
	} else if !ffNull["category"] {
		var cat string
		if err := json.Unmarshal(rawCat, &cat); err != nil || !isValidC6FinancialExceptionCategory(cat) {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "financial.category",
				Message:    fmt.Sprintf("%s %s has invalid financial.category", receipt, formatRecordKey(parts)),
			})
		}
	}

	if rawDom, ok := ff["domain"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "financial.domain",
			Message:    fmt.Sprintf("%s %s missing required field financial.domain", receipt, formatRecordKey(parts)),
		})
	} else if !ffNull["domain"] {
		var dom string
		if err := json.Unmarshal(rawDom, &dom); err != nil || !isValidA1DataSourceID(dom) {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "financial.domain",
				Message:    fmt.Sprintf("%s %s has invalid financial.domain", receipt, formatRecordKey(parts)),
			})
		}
	}

	if rawSev, ok := ff["severity"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "financial.severity",
			Message:    fmt.Sprintf("%s %s missing required field financial.severity", receipt, formatRecordKey(parts)),
		})
	} else if !ffNull["severity"] {
		var sev string
		if err := json.Unmarshal(rawSev, &sev); err != nil || (sev != "info" && sev != "warning" && sev != "blocking") {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "financial.severity",
				Message:    fmt.Sprintf("%s %s has invalid financial.severity", receipt, formatRecordKey(parts)),
			})
		}
	}

	if rawBlock, ok := ff["closeBlocking"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "financial.closeBlocking",
			Message:    fmt.Sprintf("%s %s missing required field financial.closeBlocking", receipt, formatRecordKey(parts)),
		})
	} else if !ffNull["closeBlocking"] {
		var b bool
		if err := json.Unmarshal(rawBlock, &b); err != nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "financial.closeBlocking",
				Message:    fmt.Sprintf("%s %s field financial.closeBlocking must be a boolean", receipt, formatRecordKey(parts)),
			})
		}
	}

	if rawImpact, ok := ff["financialImpact"]; ok && !ffNull["financialImpact"] {
		if _, err := parseStoredSignedUSD(rawImpact); err != nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "financial.financialImpact",
				Message:    fmt.Sprintf("%s %s has invalid financial.financialImpact: %v", receipt, formatRecordKey(parts), err),
			})
		}
	}

	if rawPeriod, ok := ff["period"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "financial.period",
			Message:    fmt.Sprintf("%s %s missing required field financial.period", receipt, formatRecordKey(parts)),
		})
	} else if !ffNull["period"] {
		var pm map[string]json.RawMessage
		if err := json.Unmarshal(rawPeriod, &pm); err != nil || pm == nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "financial.period",
				Message:    fmt.Sprintf("%s %s field financial.period must be a JSON object", receipt, formatRecordKey(parts)),
			})
		} else {
			pmNull, pmIssues := checkC6ObjectFields(receipt, parts, "financial.period", pm, a1DateRangeAllowedFields)
			issues = append(issues, pmIssues...)
			var fromDate, throughDate string
			fromOK, throughOK := false, false
			if rawFrom, ok := pm["from"]; !ok {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      "financial.period.from",
					Message:    fmt.Sprintf("%s %s missing required field financial.period.from", receipt, formatRecordKey(parts)),
				})
			} else if !pmNull["from"] {
				d, iss := validateC6CivilDate(receipt, parts, "financial.period.from", rawFrom)
				if iss != nil {
					issues = append(issues, *iss)
				} else {
					fromDate = d
					fromOK = true
				}
			}
			if rawThrough, ok := pm["through"]; !ok {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      "financial.period.through",
					Message:    fmt.Sprintf("%s %s missing required field financial.period.through", receipt, formatRecordKey(parts)),
				})
			} else if !pmNull["through"] {
				d, iss := validateC6CivilDate(receipt, parts, "financial.period.through", rawThrough)
				if iss != nil {
					issues = append(issues, *iss)
				} else {
					throughDate = d
					throughOK = true
				}
			}
			if fromOK && throughOK && fromDate > throughDate {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      "financial.period.through",
					Message:    fmt.Sprintf("%s %s financial.period.through precedes from", receipt, formatRecordKey(parts)),
				})
			}
		}
	}

	if rawTargets, ok := ff["affectedTargets"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "financial.affectedTargets",
			Message:    fmt.Sprintf("%s %s missing required field financial.affectedTargets", receipt, formatRecordKey(parts)),
		})
	} else if !ffNull["affectedTargets"] {
		var items []json.RawMessage
		if err := json.Unmarshal(rawTargets, &items); err != nil || items == nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "financial.affectedTargets",
				Message:    fmt.Sprintf("%s %s field financial.affectedTargets must be a JSON array", receipt, formatRecordKey(parts)),
			})
		} else if len(items) > 64 {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "financial.affectedTargets",
				Message:    fmt.Sprintf("%s %s field financial.affectedTargets exceeds 64 entries", receipt, formatRecordKey(parts)),
			})
		} else {
			for i, item := range items {
				var tr string
				if err := json.Unmarshal(item, &tr); err != nil {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      fmt.Sprintf("financial.affectedTargets.%d", i),
						Message:    fmt.Sprintf("%s %s financial.affectedTargets[%d] must be a string", receipt, formatRecordKey(parts), i),
					})
					continue
				}
				if _, _, err := parseCanonicalA1SourceTargetRef(tr); err != nil {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      fmt.Sprintf("financial.affectedTargets.%d", i),
						Message:    fmt.Sprintf("%s %s financial.affectedTargets[%d] invalid: %v", receipt, formatRecordKey(parts), i, err),
					})
				}
			}
		}
	}

	if rawEvidence, ok := ff["evidenceSummary"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "financial.evidenceSummary",
			Message:    fmt.Sprintf("%s %s missing required field financial.evidenceSummary", receipt, formatRecordKey(parts)),
		})
	} else if !ffNull["evidenceSummary"] {
		if iss := validateC6TextField(receipt, parts, "financial.evidenceSummary", rawEvidence, 512); iss != nil {
			issues = append(issues, *iss)
		}
	}

	if rawRule, ok := ff["sourceRule"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "financial.sourceRule",
			Message:    fmt.Sprintf("%s %s missing required field financial.sourceRule", receipt, formatRecordKey(parts)),
		})
	} else if !ffNull["sourceRule"] {
		var rule string
		if err := json.Unmarshal(rawRule, &rule); err != nil || !isValidC6DocumentID(rule) || len(rule) > 128 {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "financial.sourceRule",
				Message:    fmt.Sprintf("%s %s has invalid financial.sourceRule", receipt, formatRecordKey(parts)),
			})
		}
	}

	autoResolved := false
	if rawAuto, ok := ff["autoResolved"]; ok && !ffNull["autoResolved"] {
		if err := json.Unmarshal(rawAuto, &autoResolved); err != nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "financial.autoResolved",
				Message:    fmt.Sprintf("%s %s field financial.autoResolved must be a boolean", receipt, formatRecordKey(parts)),
			})
		} else if autoResolved && statusValid && status != "resolved" {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "financial.autoResolved",
				Message:    fmt.Sprintf("%s %s financial.autoResolved requires exception status resolved", receipt, formatRecordKey(parts)),
			})
		}
	}

	if rawReason, ok := ff["resolvedReason"]; ok && !ffNull["resolvedReason"] {
		if iss := validateC6TextField(receipt, parts, "financial.resolvedReason", rawReason, 256); iss != nil {
			issues = append(issues, *iss)
		}
	} else if autoResolved {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "financial.resolvedReason",
			Message:    fmt.Sprintf("%s %s requires financial.resolvedReason when financial.autoResolved is true", receipt, formatRecordKey(parts)),
		})
	}

	return issues
}

var (
	c7MonthlyCloseAllowedFields = map[string]struct{}{
		"month": {}, "monthStart": {}, "monthEnd": {}, "closedAsOf": {},
		"snapshotDigest": {}, "domainDigests": {}, "gates": {}, "balanceSheet": {},
		"sweepSummary": {}, "mandateSummary": {}, "reviewSummary": {}, "completenessSummary": {},
		"restatement": {}, "notes": {},
	}
	c7MonthlyCloseRestatementAllowedFields = map[string]struct{}{
		"priorRevision": {}, "priorSnapshotDigest": {}, "triggerMonth": {},
		"cascaded": {}, "reason": {}, "grossAccountDelta": {}, "netWorthDelta": {},
		"aggregateMaterialityImpact": {}, "authorizationMode": {}, "approvedBy": {},
		"standingAuthGrantId": {}, "standingAuthActorId": {}, "standingAuthUsageId": {},
		"supportingEvidenceRefs": {},
	}
	c7MonthlyCloseGateAllowedFields = map[string]struct{}{
		"code": {}, "blocking": {}, "status": {}, "message": {}, "details": {},
	}
	c7BalanceSheetAllowedFields = map[string]struct{}{
		"asOf": {}, "currency": {}, "complete": {}, "knownAssets": {},
		"knownLiabilities": {}, "knownNetWorth": {}, "netWorth": {},
		"cash": {}, "investments": {}, "debt": {}, "realEstate": {},
		"otherAssets": {}, "accounts": {}, "missingValuationRefs": {},
	}
	c7BalanceSheetSleeveAllowedFields = map[string]struct{}{
		"knownTotal": {}, "total": {}, "accountCount": {}, "missingCount": {}, "complete": {},
	}
	c7BalanceSheetAccountAllowedFields = map[string]struct{}{
		"sleeve": {}, "source": {}, "id": {}, "date": {}, "native": {}, "value": {}, "missingReason": {},
	}
	c7SweepSummaryAllowedFields = map[string]struct{}{
		"readiness": {}, "quoteDate": {}, "throughDate": {}, "destinationAccountId": {},
		"reserveFloor": {}, "shareBps": {}, "surplus": {}, "proposedTransfer": {},
		"limitingConstraint": {}, "missingInputs": {},
	}
	c7MandateSummaryAllowedFields = map[string]struct{}{
		"asOf": {}, "mandateRevision": {}, "overallStatus": {}, "complete": {}, "summary": {},
	}
	c7MandateComplianceSummaryAllowedFields = map[string]struct{}{
		"totalRules": {}, "passCount": {}, "warnCount": {}, "breachCount": {},
		"incompleteCount": {}, "notApplicableCount": {}, "materialBreachCount": {}, "materialWarnCount": {},
	}
	c7ReviewSummaryAllowedFields = map[string]struct{}{
		"scenario": {}, "asOf": {}, "cashSource": {}, "engineVersion": {},
		"netWorth": {}, "liquidNetWorth": {}, "cash": {}, "stocks": {}, "warnings": {},
	}
	c7CompletenessSummaryAllowedFields = map[string]struct{}{
		"period": {}, "asOf": {}, "status": {}, "closeReady": {}, "strictReconciled": {},
		"openBlockingCount": {}, "authorizedCount": {}, "pendingSettlements": {}, "missingCoverageRefs": {},
	}
	c7CompletenessStatuses = map[string]struct{}{
		"complete_reconciled":                 {},
		"complete_with_authorized_exceptions": {},
		"awaiting_settlement":                 {},
		"awaiting_sync":                       {},
		"missing_coverage":                    {},
		"stale":                               {},
		"unreconciled":                        {},
		"ambiguous":                           {},
		"unsupported":                         {},
		"policy_excluded":                     {},
	}
	c7MonthlyCloseGateFinancialCompleteness = "financial_completeness"
	c7CanonicalGateOrder                    = [6]string{
		"budget_close",
		"bank_reconciliation",
		"card_statements",
		"quote_freshness",
		"sweep_review",
		"mandate_compliance",
	}
)

func isValidC7MonthKey(month string) bool {
	if len(month) != 7 || month[4] != '-' {
		return false
	}
	for i := 0; i < 7; i++ {
		if i == 4 {
			continue
		}
		if month[i] < '0' || month[i] > '9' {
			return false
		}
	}
	t, err := time.Parse("2006-01", month)
	if err != nil || t.Format("2006-01") != month {
		return false
	}
	return t.Year() >= 1900 && t.Year() <= 2199
}

func c7MonthBounds(month string) (monthStart, monthEnd string, ok bool) {
	if !isValidC7MonthKey(month) {
		return "", "", false
	}
	t, err := time.Parse("2006-01", month)
	if err != nil {
		return "", "", false
	}
	return t.Format("2006-01-02"), t.AddDate(0, 1, -1).Format("2006-01-02"), true
}

func validateC7CivilDate(receipt string, parts []string, field string, raw json.RawMessage) (string, *IntegrityIssue) {
	d, iss := validateC6CivilDate(receipt, parts, field, raw)
	if iss != nil {
		return "", iss
	}
	year, _ := strconv.Atoi(d[:4])
	if year < 1900 || year > 2199 {
		return "", &IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      field,
			Message:    fmt.Sprintf("%s %s field %s year %d must be between 1900 and 2199", receipt, formatRecordKey(parts), field, year),
		}
	}
	return d, nil
}

func parseStoredSignedUSD(raw json.RawMessage) (int64, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
		return 0, errors.New("USD amount must be a JSON object")
	}
	if len(fields) != 2 {
		return 0, errors.New("USD amount must contain exactly currency and amount")
	}
	var currency, amount string
	if err := json.Unmarshal(fields["currency"], &currency); err != nil || currency != "USD" {
		return 0, errors.New("expected currency USD")
	}
	if err := json.Unmarshal(fields["amount"], &amount); err != nil || amount == "" {
		return 0, errors.New("USD amount must be a decimal string")
	}
	unsigned := strings.TrimPrefix(amount, "-")
	whole, frac, hasDot := strings.Cut(unsigned, ".")
	if whole == "" || (len(whole) > 1 && whole[0] == '0') {
		return 0, errors.New("USD amount must be a canonical decimal")
	}
	for i := 0; i < len(whole); i++ {
		if whole[i] < '0' || whole[i] > '9' {
			return 0, errors.New("USD amount must contain only digits")
		}
	}
	if hasDot {
		if len(frac) < 1 || len(frac) > 2 {
			return 0, errors.New("USD amount must have at most two fractional digits")
		}
		for i := 0; i < len(frac); i++ {
			if frac[i] < '0' || frac[i] > '9' {
				return 0, errors.New("USD amount fractional part must contain only digits")
			}
		}
	}
	digits := whole + (frac + "00")[:2]
	if strings.HasPrefix(amount, "-") {
		digits = "-" + digits
	}
	cents, err := strconv.ParseInt(digits, 10, 64)
	if err != nil {
		return 0, errors.New("USD amount outside signed 64-bit cents")
	}
	return cents, nil
}

func parseStoredBalance(raw json.RawMessage) (int64, bool, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
		return 0, false, errors.New("balance must be a JSON object")
	}
	rawStatus, ok := fields["status"]
	if !ok {
		return 0, false, errors.New("balance missing status")
	}
	var status string
	if err := json.Unmarshal(rawStatus, &status); err != nil {
		return 0, false, errors.New("balance status must be a string")
	}
	switch status {
	case "unknown":
		if len(fields) != 1 {
			return 0, false, errors.New("unknown balance must contain only status")
		}
		return 0, false, nil
	case "known":
		if len(fields) != 2 {
			return 0, false, errors.New("known balance must contain only status and value")
		}
		rawVal, hasVal := fields["value"]
		if !hasVal || bytes.Equal(bytes.TrimSpace(rawVal), []byte("null")) {
			return 0, false, errors.New("known balance requires non-null value")
		}
		cents, err := parseStoredSignedUSD(rawVal)
		if err != nil {
			return 0, false, err
		}
		return cents, true, nil
	default:
		return 0, false, fmt.Errorf("balance status %q must be known or unknown", status)
	}
}

func parseStoredNativeCurrencyAmount(raw json.RawMessage) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
		return errors.New("native amount must be a JSON object")
	}
	if len(fields) != 2 {
		return errors.New("native amount must contain exactly currency and amount")
	}
	var currency, amount string
	if err := json.Unmarshal(fields["currency"], &currency); err != nil || len(currency) != 3 {
		return errors.New("native currency must be a 3-letter uppercase ISO code")
	}
	for i := 0; i < 3; i++ {
		if currency[i] < 'A' || currency[i] > 'Z' {
			return errors.New("native currency must be a 3-letter uppercase ISO code")
		}
	}
	if err := json.Unmarshal(fields["amount"], &amount); err != nil || amount == "" {
		return errors.New("native amount must be a decimal string")
	}
	unsigned := strings.TrimPrefix(amount, "-")
	whole, frac, hasDot := strings.Cut(unsigned, ".")
	if whole == "" || len(whole) > 20 || (len(whole) > 1 && whole[0] == '0') {
		return errors.New("native amount must be a canonical decimal")
	}
	for i := 0; i < len(whole); i++ {
		if whole[i] < '0' || whole[i] > '9' {
			return errors.New("native amount must contain only digits")
		}
	}
	if hasDot {
		if len(frac) < 1 || len(frac) > 12 {
			return errors.New("native amount fractional part must have 1 to 12 digits")
		}
		for i := 0; i < len(frac); i++ {
			if frac[i] < '0' || frac[i] > '9' {
				return errors.New("native amount fractional part must contain only digits")
			}
		}
	}
	return nil
}

func validateC7StringSlice(receipt string, parts []string, field string, raw json.RawMessage) ([]string, []IntegrityIssue) {
	var rawItems []json.RawMessage
	if err := json.Unmarshal(raw, &rawItems); err != nil {
		return nil, []IntegrityIssue{{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      field,
			Message:    fmt.Sprintf("%s %s field %s must be an array", receipt, formatRecordKey(parts), field),
		}}
	}
	var issues []IntegrityIssue
	out := make([]string, 0, len(rawItems))
	for i, itemRaw := range rawItems {
		itemField := fmt.Sprintf("%s[%d]", field, i)
		if bytes.Equal(bytes.TrimSpace(itemRaw), []byte("null")) {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      itemField,
				Message:    fmt.Sprintf("%s %s field %s must not be null", receipt, formatRecordKey(parts), itemField),
			})
			continue
		}
		var s string
		if err := json.Unmarshal(itemRaw, &s); err != nil || !utf8.ValidString(s) {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      itemField,
				Message:    fmt.Sprintf("%s %s field %s must be a valid UTF-8 string", receipt, formatRecordKey(parts), itemField),
			})
			continue
		}
		out = append(out, s)
	}
	return out, issues
}

func validateC7BalanceSheetSleeve(receipt string, parts []string, prefix string, raw json.RawMessage) []IntegrityIssue {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
		return []IntegrityIssue{{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      prefix,
			Message:    fmt.Sprintf("%s %s field %s must be a JSON object", receipt, formatRecordKey(parts), prefix),
		}}
	}
	nullField, issues := checkC6ObjectFields(receipt, parts, prefix, fields, c7BalanceSheetSleeveAllowedFields)

	var knownTotalCents int64
	hasKnownTotal := false
	if rawKT, ok := fields["knownTotal"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      prefix + ".knownTotal",
			Message:    fmt.Sprintf("%s %s missing required field %s.knownTotal", receipt, formatRecordKey(parts), prefix),
		})
	} else if !nullField["knownTotal"] {
		c, err := parseStoredSignedUSD(rawKT)
		if err != nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      prefix + ".knownTotal",
				Message:    fmt.Sprintf("%s %s has invalid %s.knownTotal: %v", receipt, formatRecordKey(parts), prefix, err),
			})
		} else {
			knownTotalCents = c
			hasKnownTotal = true
		}
	}

	var totalCents int64
	var totalKnown bool
	hasTotal := false
	if rawTot, ok := fields["total"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      prefix + ".total",
			Message:    fmt.Sprintf("%s %s missing required field %s.total", receipt, formatRecordKey(parts), prefix),
		})
	} else if !nullField["total"] {
		c, known, err := parseStoredBalance(rawTot)
		if err != nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      prefix + ".total",
				Message:    fmt.Sprintf("%s %s has invalid %s.total: %v", receipt, formatRecordKey(parts), prefix, err),
			})
		} else {
			totalCents = c
			totalKnown = known
			hasTotal = true
		}
	}

	var acctCount int64
	hasAcctCount := false
	if rawAC, ok := fields["accountCount"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      prefix + ".accountCount",
			Message:    fmt.Sprintf("%s %s missing required field %s.accountCount", receipt, formatRecordKey(parts), prefix),
		})
	} else if !nullField["accountCount"] {
		n, err := parseExactNonNegativeInt64(rawAC)
		if err != nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      prefix + ".accountCount",
				Message:    fmt.Sprintf("%s %s has invalid %s.accountCount: %v", receipt, formatRecordKey(parts), prefix, err),
			})
		} else {
			acctCount = n
			hasAcctCount = true
		}
	}

	var missCount int64
	hasMissCount := false
	if rawMC, ok := fields["missingCount"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      prefix + ".missingCount",
			Message:    fmt.Sprintf("%s %s missing required field %s.missingCount", receipt, formatRecordKey(parts), prefix),
		})
	} else if !nullField["missingCount"] {
		n, err := parseExactNonNegativeInt64(rawMC)
		if err != nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      prefix + ".missingCount",
				Message:    fmt.Sprintf("%s %s has invalid %s.missingCount: %v", receipt, formatRecordKey(parts), prefix, err),
			})
		} else {
			missCount = n
			hasMissCount = true
			if hasAcctCount && missCount > acctCount {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      prefix + ".missingCount",
					Message:    fmt.Sprintf("%s %s field %s.missingCount exceeds accountCount", receipt, formatRecordKey(parts), prefix),
				})
			}
		}
	}

	var complete bool
	hasComplete := false
	if rawComp, ok := fields["complete"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      prefix + ".complete",
			Message:    fmt.Sprintf("%s %s missing required field %s.complete", receipt, formatRecordKey(parts), prefix),
		})
	} else if !nullField["complete"] {
		if err := json.Unmarshal(rawComp, &complete); err != nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      prefix + ".complete",
				Message:    fmt.Sprintf("%s %s field %s.complete must be a boolean", receipt, formatRecordKey(parts), prefix),
			})
		} else {
			hasComplete = true
		}
	}

	if hasComplete && hasMissCount {
		wantComplete := missCount == 0
		if complete != wantComplete {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      prefix + ".complete",
				Message:    fmt.Sprintf("%s %s field %s.complete must be %t when missingCount is %d", receipt, formatRecordKey(parts), prefix, wantComplete, missCount),
			})
		}
	}
	if hasComplete && hasTotal {
		if complete && (!totalKnown || (hasKnownTotal && totalCents != knownTotalCents)) {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      prefix + ".total",
				Message:    fmt.Sprintf("%s %s complete sleeve %s must carry known total equal to knownTotal", receipt, formatRecordKey(parts), prefix),
			})
		}
		if !complete && totalKnown {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      prefix + ".total",
				Message:    fmt.Sprintf("%s %s incomplete sleeve %s must carry unknown total", receipt, formatRecordKey(parts), prefix),
			})
		}
	}
	return issues
}

func validateC7BalanceSheet(receipt string, parts []string, wantMonthEnd string, raw json.RawMessage) []IntegrityIssue {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
		return []IntegrityIssue{{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "balanceSheet",
			Message:    fmt.Sprintf("%s %s field balanceSheet must be a JSON object", receipt, formatRecordKey(parts)),
		}}
	}
	nullField, issues := checkC6ObjectFields(receipt, parts, "balanceSheet", fields, c7BalanceSheetAllowedFields)

	if rawAsOf, ok := fields["asOf"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "balanceSheet.asOf",
			Message:    fmt.Sprintf("%s %s missing required field balanceSheet.asOf", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["asOf"] {
		asOf, iss := validateC7CivilDate(receipt, parts, "balanceSheet.asOf", rawAsOf)
		if iss != nil {
			issues = append(issues, *iss)
		} else if wantMonthEnd != "" && asOf != wantMonthEnd {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "balanceSheet.asOf",
				Message:    fmt.Sprintf("%s %s balanceSheet.asOf %q must match monthEnd %q", receipt, formatRecordKey(parts), asOf, wantMonthEnd),
			})
		}
	}

	if rawCur, ok := fields["currency"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "balanceSheet.currency",
			Message:    fmt.Sprintf("%s %s missing required field balanceSheet.currency", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["currency"] {
		var cur string
		if err := json.Unmarshal(rawCur, &cur); err != nil || cur != "USD" {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "balanceSheet.currency",
				Message:    fmt.Sprintf("%s %s balanceSheet.currency must be USD", receipt, formatRecordKey(parts)),
			})
		}
	}

	var knownAssetsCents int64
	hasKnownAssets := false
	if rawKA, ok := fields["knownAssets"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "balanceSheet.knownAssets",
			Message:    fmt.Sprintf("%s %s missing required field balanceSheet.knownAssets", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["knownAssets"] {
		c, err := parseStoredNonNegativeUSD(rawKA, math.MaxInt64)
		if err != nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "balanceSheet.knownAssets",
				Message:    fmt.Sprintf("%s %s has invalid balanceSheet.knownAssets: %v", receipt, formatRecordKey(parts), err),
			})
		} else {
			knownAssetsCents = c
			hasKnownAssets = true
		}
	}

	var knownLiabCents int64
	hasKnownLiab := false
	if rawKL, ok := fields["knownLiabilities"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "balanceSheet.knownLiabilities",
			Message:    fmt.Sprintf("%s %s missing required field balanceSheet.knownLiabilities", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["knownLiabilities"] {
		c, err := parseStoredNonNegativeUSD(rawKL, math.MaxInt64)
		if err != nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "balanceSheet.knownLiabilities",
				Message:    fmt.Sprintf("%s %s has invalid balanceSheet.knownLiabilities: %v", receipt, formatRecordKey(parts), err),
			})
		} else {
			knownLiabCents = c
			hasKnownLiab = true
		}
	}

	var knownNWCents int64
	hasKnownNW := false
	if rawKNW, ok := fields["knownNetWorth"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "balanceSheet.knownNetWorth",
			Message:    fmt.Sprintf("%s %s missing required field balanceSheet.knownNetWorth", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["knownNetWorth"] {
		c, err := parseStoredSignedUSD(rawKNW)
		if err != nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "balanceSheet.knownNetWorth",
				Message:    fmt.Sprintf("%s %s has invalid balanceSheet.knownNetWorth: %v", receipt, formatRecordKey(parts), err),
			})
		} else {
			knownNWCents = c
			hasKnownNW = true
			if hasKnownAssets && hasKnownLiab {
				want := new(big.Int).Sub(big.NewInt(knownAssetsCents), big.NewInt(knownLiabCents))
				if !want.IsInt64() || want.Int64() != knownNWCents {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      "balanceSheet.knownNetWorth",
						Message:    fmt.Sprintf("%s %s balanceSheet.knownNetWorth must equal knownAssets minus knownLiabilities", receipt, formatRecordKey(parts)),
					})
				}
			}
		}
	}

	var nwCents int64
	var nwKnown bool
	hasNW := false
	if rawNW, ok := fields["netWorth"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "balanceSheet.netWorth",
			Message:    fmt.Sprintf("%s %s missing required field balanceSheet.netWorth", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["netWorth"] {
		c, known, err := parseStoredBalance(rawNW)
		if err != nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "balanceSheet.netWorth",
				Message:    fmt.Sprintf("%s %s has invalid balanceSheet.netWorth: %v", receipt, formatRecordKey(parts), err),
			})
		} else {
			nwCents = c
			nwKnown = known
			hasNW = true
		}
	}

	for _, sleeveName := range []string{"cash", "investments", "debt", "realEstate", "otherAssets"} {
		if rawSleeve, ok := fields[sleeveName]; !ok {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "balanceSheet." + sleeveName,
				Message:    fmt.Sprintf("%s %s missing required field balanceSheet.%s", receipt, formatRecordKey(parts), sleeveName),
			})
		} else if !nullField[sleeveName] {
			issues = append(issues, validateC7BalanceSheetSleeve(receipt, parts, "balanceSheet."+sleeveName, rawSleeve)...)
		}
	}

	acctCount := 0
	hasAccts := false
	if rawAccts, ok := fields["accounts"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "balanceSheet.accounts",
			Message:    fmt.Sprintf("%s %s missing required field balanceSheet.accounts", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["accounts"] {
		var acctItems []json.RawMessage
		if err := json.Unmarshal(rawAccts, &acctItems); err != nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "balanceSheet.accounts",
				Message:    fmt.Sprintf("%s %s field balanceSheet.accounts must be an array", receipt, formatRecordKey(parts)),
			})
		} else {
			hasAccts = true
			acctCount = len(acctItems)
			for i, itemRaw := range acctItems {
				itemPrefix := fmt.Sprintf("balanceSheet.accounts[%d]", i)
				if bytes.Equal(bytes.TrimSpace(itemRaw), []byte("null")) {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      itemPrefix,
						Message:    fmt.Sprintf("%s %s field %s must not be null", receipt, formatRecordKey(parts), itemPrefix),
					})
					continue
				}
				var af map[string]json.RawMessage
				if err := json.Unmarshal(itemRaw, &af); err != nil || af == nil {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      itemPrefix,
						Message:    fmt.Sprintf("%s %s field %s must be a JSON object", receipt, formatRecordKey(parts), itemPrefix),
					})
					continue
				}
				afNull, afIssues := checkC6ObjectFields(receipt, parts, itemPrefix, af, c7BalanceSheetAccountAllowedFields)
				issues = append(issues, afIssues...)

				if rawSl, ok := af["sleeve"]; !ok {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      itemPrefix + ".sleeve",
						Message:    fmt.Sprintf("%s %s missing required field %s.sleeve", receipt, formatRecordKey(parts), itemPrefix),
					})
				} else if !afNull["sleeve"] {
					var sl string
					if err := json.Unmarshal(rawSl, &sl); err != nil ||
						(sl != "cash" && sl != "investments" && sl != "debt" && sl != "realEstate" && sl != "otherAssets") {
						issues = append(issues, IntegrityIssue{
							Code:       "invalid_json",
							Collection: receipt,
							Key:        parts,
							Field:      itemPrefix + ".sleeve",
							Message:    fmt.Sprintf("%s %s has invalid %s.sleeve", receipt, formatRecordKey(parts), itemPrefix),
						})
					}
				}

				if rawSrc, ok := af["source"]; !ok {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      itemPrefix + ".source",
						Message:    fmt.Sprintf("%s %s missing required field %s.source", receipt, formatRecordKey(parts), itemPrefix),
					})
				} else if !afNull["source"] {
					var src string
					if err := json.Unmarshal(rawSrc, &src); err != nil || strings.TrimSpace(src) == "" {
						issues = append(issues, IntegrityIssue{
							Code:       "invalid_json",
							Collection: receipt,
							Key:        parts,
							Field:      itemPrefix + ".source",
							Message:    fmt.Sprintf("%s %s field %s.source must be a nonblank string", receipt, formatRecordKey(parts), itemPrefix),
						})
					}
				}

				if rawID, ok := af["id"]; !ok {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      itemPrefix + ".id",
						Message:    fmt.Sprintf("%s %s missing required field %s.id", receipt, formatRecordKey(parts), itemPrefix),
					})
				} else if !afNull["id"] {
					var aid string
					if err := json.Unmarshal(rawID, &aid); err != nil || strings.TrimSpace(aid) == "" {
						issues = append(issues, IntegrityIssue{
							Code:       "invalid_json",
							Collection: receipt,
							Key:        parts,
							Field:      itemPrefix + ".id",
							Message:    fmt.Sprintf("%s %s field %s.id must be a nonblank string", receipt, formatRecordKey(parts), itemPrefix),
						})
					}
				}

				if rawDate, ok := af["date"]; ok && !afNull["date"] {
					var ds string
					if err := json.Unmarshal(rawDate, &ds); err != nil {
						issues = append(issues, IntegrityIssue{
							Code:       "invalid_json",
							Collection: receipt,
							Key:        parts,
							Field:      itemPrefix + ".date",
							Message:    fmt.Sprintf("%s %s field %s.date must be a string", receipt, formatRecordKey(parts), itemPrefix),
						})
					} else if ds != "" {
						if _, iss := validateC7CivilDate(receipt, parts, itemPrefix+".date", rawDate); iss != nil {
							issues = append(issues, *iss)
						}
					}
				}

				if rawNat, ok := af["native"]; ok && !afNull["native"] {
					if err := parseStoredNativeCurrencyAmount(rawNat); err != nil {
						issues = append(issues, IntegrityIssue{
							Code:       "invalid_json",
							Collection: receipt,
							Key:        parts,
							Field:      itemPrefix + ".native",
							Message:    fmt.Sprintf("%s %s has invalid %s.native: %v", receipt, formatRecordKey(parts), itemPrefix, err),
						})
					}
				}

				var valKnown bool
				hasVal := false
				if rawVal, ok := af["value"]; !ok {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      itemPrefix + ".value",
						Message:    fmt.Sprintf("%s %s missing required field %s.value", receipt, formatRecordKey(parts), itemPrefix),
					})
				} else if !afNull["value"] {
					_, known, err := parseStoredBalance(rawVal)
					if err != nil {
						issues = append(issues, IntegrityIssue{
							Code:       "invalid_json",
							Collection: receipt,
							Key:        parts,
							Field:      itemPrefix + ".value",
							Message:    fmt.Sprintf("%s %s has invalid %s.value: %v", receipt, formatRecordKey(parts), itemPrefix, err),
						})
					} else {
						valKnown = known
						hasVal = true
					}
				}

				var missingReason string
				hasMissingReasonField := false
				if rawMR, ok := af["missingReason"]; ok && !afNull["missingReason"] {
					if err := json.Unmarshal(rawMR, &missingReason); err != nil {
						issues = append(issues, IntegrityIssue{
							Code:       "invalid_json",
							Collection: receipt,
							Key:        parts,
							Field:      itemPrefix + ".missingReason",
							Message:    fmt.Sprintf("%s %s field %s.missingReason must be a string", receipt, formatRecordKey(parts), itemPrefix),
						})
					} else {
						hasMissingReasonField = true
					}
				}
				if hasVal {
					if valKnown && hasMissingReasonField && missingReason != "" {
						issues = append(issues, IntegrityIssue{
							Code:       "invalid_json",
							Collection: receipt,
							Key:        parts,
							Field:      itemPrefix + ".missingReason",
							Message:    fmt.Sprintf("%s %s field %s.missingReason must be omitted when value is known", receipt, formatRecordKey(parts), itemPrefix),
						})
					} else if !valKnown && strings.TrimSpace(missingReason) == "" {
						issues = append(issues, IntegrityIssue{
							Code:       "invalid_json",
							Collection: receipt,
							Key:        parts,
							Field:      itemPrefix + ".missingReason",
							Message:    fmt.Sprintf("%s %s field %s.missingReason is required when value is unknown", receipt, formatRecordKey(parts), itemPrefix),
						})
					}
				}
			}
		}
	}

	missingRefCount := 0
	hasMissingRefs := false
	if rawRefs, ok := fields["missingValuationRefs"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "balanceSheet.missingValuationRefs",
			Message:    fmt.Sprintf("%s %s missing required field balanceSheet.missingValuationRefs", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["missingValuationRefs"] {
		refs, refIssues := validateC7StringSlice(receipt, parts, "balanceSheet.missingValuationRefs", rawRefs)
		issues = append(issues, refIssues...)
		if len(refIssues) == 0 {
			hasMissingRefs = true
			missingRefCount = len(refs)
		}
	}

	var complete bool
	hasComplete := false
	if rawComp, ok := fields["complete"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "balanceSheet.complete",
			Message:    fmt.Sprintf("%s %s missing required field balanceSheet.complete", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["complete"] {
		if err := json.Unmarshal(rawComp, &complete); err != nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "balanceSheet.complete",
				Message:    fmt.Sprintf("%s %s field balanceSheet.complete must be a boolean", receipt, formatRecordKey(parts)),
			})
		} else {
			hasComplete = true
		}
	}

	if hasComplete && hasAccts && hasMissingRefs {
		wantComplete := missingRefCount == 0 && acctCount > 0
		if complete != wantComplete {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "balanceSheet.complete",
				Message:    fmt.Sprintf("%s %s balanceSheet.complete must be %t for %d accounts and %d missing valuation refs", receipt, formatRecordKey(parts), wantComplete, acctCount, missingRefCount),
			})
		}
	}
	if hasComplete && hasNW {
		if complete && (!nwKnown || (hasKnownNW && nwCents != knownNWCents)) {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "balanceSheet.netWorth",
				Message:    fmt.Sprintf("%s %s complete balanceSheet must carry known netWorth equal to knownNetWorth", receipt, formatRecordKey(parts)),
			})
		}
		if !complete && nwKnown {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "balanceSheet.netWorth",
				Message:    fmt.Sprintf("%s %s incomplete balanceSheet must carry unknown netWorth", receipt, formatRecordKey(parts)),
			})
		}
	}
	return issues
}

func validateC7SweepSummary(receipt string, parts []string, raw json.RawMessage) []IntegrityIssue {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
		return []IntegrityIssue{{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "sweepSummary",
			Message:    fmt.Sprintf("%s %s field sweepSummary must be a JSON object", receipt, formatRecordKey(parts)),
		}}
	}
	nullField, issues := checkC6ObjectFields(receipt, parts, "sweepSummary", fields, c7SweepSummaryAllowedFields)

	if rawR, ok := fields["readiness"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "sweepSummary.readiness",
			Message:    fmt.Sprintf("%s %s missing required field sweepSummary.readiness", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["readiness"] {
		var s string
		if err := json.Unmarshal(rawR, &s); err != nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "sweepSummary.readiness",
				Message:    fmt.Sprintf("%s %s field sweepSummary.readiness must be a string", receipt, formatRecordKey(parts)),
			})
		}
	}

	for _, df := range []string{"quoteDate", "throughDate"} {
		if rawD, ok := fields[df]; !ok {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "sweepSummary." + df,
				Message:    fmt.Sprintf("%s %s missing required field sweepSummary.%s", receipt, formatRecordKey(parts), df),
			})
		} else if !nullField[df] {
			if _, iss := validateC7CivilDate(receipt, parts, "sweepSummary."+df, rawD); iss != nil {
				issues = append(issues, *iss)
			}
		}
	}

	for _, optStr := range []string{"destinationAccountId", "limitingConstraint"} {
		if rawS, ok := fields[optStr]; ok && !nullField[optStr] {
			var s string
			if err := json.Unmarshal(rawS, &s); err != nil {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      "sweepSummary." + optStr,
					Message:    fmt.Sprintf("%s %s field sweepSummary.%s must be a string", receipt, formatRecordKey(parts), optStr),
				})
			}
		}
	}

	if rawRF, ok := fields["reserveFloor"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "sweepSummary.reserveFloor",
			Message:    fmt.Sprintf("%s %s missing required field sweepSummary.reserveFloor", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["reserveFloor"] {
		if _, err := parseStoredNonNegativeUSD(rawRF, math.MaxInt64); err != nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "sweepSummary.reserveFloor",
				Message:    fmt.Sprintf("%s %s has invalid sweepSummary.reserveFloor: %v", receipt, formatRecordKey(parts), err),
			})
		}
	}

	if rawBps, ok := fields["shareBps"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "sweepSummary.shareBps",
			Message:    fmt.Sprintf("%s %s missing required field sweepSummary.shareBps", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["shareBps"] {
		n, err := parseExactNonNegativeInt64(rawBps)
		if err != nil || n > 10000 {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "sweepSummary.shareBps",
				Message:    fmt.Sprintf("%s %s field sweepSummary.shareBps must be an integer between 0 and 10000", receipt, formatRecordKey(parts)),
			})
		}
	}

	for _, bf := range []string{"surplus", "proposedTransfer"} {
		if rawB, ok := fields[bf]; !ok {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "sweepSummary." + bf,
				Message:    fmt.Sprintf("%s %s missing required field sweepSummary.%s", receipt, formatRecordKey(parts), bf),
			})
		} else if !nullField[bf] {
			if _, _, err := parseStoredBalance(rawB); err != nil {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      "sweepSummary." + bf,
					Message:    fmt.Sprintf("%s %s has invalid sweepSummary.%s: %v", receipt, formatRecordKey(parts), bf, err),
				})
			}
		}
	}

	if rawMI, ok := fields["missingInputs"]; ok && !nullField["missingInputs"] {
		_, miIssues := validateC7StringSlice(receipt, parts, "sweepSummary.missingInputs", rawMI)
		issues = append(issues, miIssues...)
	}
	return issues
}

func validateC7MandateSummary(receipt string, parts []string, raw json.RawMessage) []IntegrityIssue {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
		return []IntegrityIssue{{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "mandateSummary",
			Message:    fmt.Sprintf("%s %s field mandateSummary must be a JSON object", receipt, formatRecordKey(parts)),
		}}
	}
	nullField, issues := checkC6ObjectFields(receipt, parts, "mandateSummary", fields, c7MandateSummaryAllowedFields)

	if rawAsOf, ok := fields["asOf"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "mandateSummary.asOf",
			Message:    fmt.Sprintf("%s %s missing required field mandateSummary.asOf", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["asOf"] {
		if _, iss := validateC7CivilDate(receipt, parts, "mandateSummary.asOf", rawAsOf); iss != nil {
			issues = append(issues, *iss)
		}
	}

	if rawRev, ok := fields["mandateRevision"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "mandateSummary.mandateRevision",
			Message:    fmt.Sprintf("%s %s missing required field mandateSummary.mandateRevision", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["mandateRevision"] {
		var revStr string
		if err := json.Unmarshal(rawRev, &revStr); err != nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "mandateSummary.mandateRevision",
				Message:    fmt.Sprintf("%s %s field mandateSummary.mandateRevision must be a string", receipt, formatRecordKey(parts)),
			})
		}
	}

	if rawOS, ok := fields["overallStatus"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "mandateSummary.overallStatus",
			Message:    fmt.Sprintf("%s %s missing required field mandateSummary.overallStatus", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["overallStatus"] {
		var osStr string
		if err := json.Unmarshal(rawOS, &osStr); err != nil ||
			(osStr != "pass" && osStr != "warn" && osStr != "breach" && osStr != "incomplete" && osStr != "not_applicable") {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "mandateSummary.overallStatus",
				Message:    fmt.Sprintf("%s %s has invalid mandateSummary.overallStatus", receipt, formatRecordKey(parts)),
			})
		}
	}

	if rawComp, ok := fields["complete"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "mandateSummary.complete",
			Message:    fmt.Sprintf("%s %s missing required field mandateSummary.complete", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["complete"] {
		var b bool
		if err := json.Unmarshal(rawComp, &b); err != nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "mandateSummary.complete",
				Message:    fmt.Sprintf("%s %s field mandateSummary.complete must be a boolean", receipt, formatRecordKey(parts)),
			})
		}
	}

	if rawSum, ok := fields["summary"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "mandateSummary.summary",
			Message:    fmt.Sprintf("%s %s missing required field mandateSummary.summary", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["summary"] {
		var sf map[string]json.RawMessage
		if err := json.Unmarshal(rawSum, &sf); err != nil || sf == nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "mandateSummary.summary",
				Message:    fmt.Sprintf("%s %s field mandateSummary.summary must be a JSON object", receipt, formatRecordKey(parts)),
			})
		} else {
			sfNull, sfIssues := checkC6ObjectFields(receipt, parts, "mandateSummary.summary", sf, c7MandateComplianceSummaryAllowedFields)
			issues = append(issues, sfIssues...)
			keys := make([]string, 0, len(sf))
			for k := range sf {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				if _, allowed := c7MandateComplianceSummaryAllowedFields[k]; !allowed || sfNull[k] {
					continue
				}
				if _, err := parseExactNonNegativeInt64(sf[k]); err != nil {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      "mandateSummary.summary." + k,
						Message:    fmt.Sprintf("%s %s field mandateSummary.summary.%s must be a non-negative integer", receipt, formatRecordKey(parts), k),
					})
				}
			}
		}
	}
	return issues
}

func validateC7ReviewSummary(receipt string, parts []string, raw json.RawMessage) []IntegrityIssue {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
		return []IntegrityIssue{{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "reviewSummary",
			Message:    fmt.Sprintf("%s %s field reviewSummary must be a JSON object", receipt, formatRecordKey(parts)),
		}}
	}
	nullField, issues := checkC6ObjectFields(receipt, parts, "reviewSummary", fields, c7ReviewSummaryAllowedFields)

	for _, sf := range []string{"scenario", "cashSource", "engineVersion"} {
		if rawS, ok := fields[sf]; !ok {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "reviewSummary." + sf,
				Message:    fmt.Sprintf("%s %s missing required field reviewSummary.%s", receipt, formatRecordKey(parts), sf),
			})
		} else if !nullField[sf] {
			var s string
			if err := json.Unmarshal(rawS, &s); err != nil {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      "reviewSummary." + sf,
					Message:    fmt.Sprintf("%s %s field reviewSummary.%s must be a string", receipt, formatRecordKey(parts), sf),
				})
			}
		}
	}

	if rawAsOf, ok := fields["asOf"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "reviewSummary.asOf",
			Message:    fmt.Sprintf("%s %s missing required field reviewSummary.asOf", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["asOf"] {
		if _, iss := validateC7CivilDate(receipt, parts, "reviewSummary.asOf", rawAsOf); iss != nil {
			issues = append(issues, *iss)
		}
	}

	for _, uf := range []string{"netWorth", "liquidNetWorth", "cash", "stocks"} {
		if rawU, ok := fields[uf]; !ok {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "reviewSummary." + uf,
				Message:    fmt.Sprintf("%s %s missing required field reviewSummary.%s", receipt, formatRecordKey(parts), uf),
			})
		} else if !nullField[uf] {
			if _, err := parseStoredSignedUSD(rawU); err != nil {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      "reviewSummary." + uf,
					Message:    fmt.Sprintf("%s %s has invalid reviewSummary.%s: %v", receipt, formatRecordKey(parts), uf, err),
				})
			}
		}
	}

	if rawW, ok := fields["warnings"]; ok && !nullField["warnings"] {
		_, wIssues := validateC7StringSlice(receipt, parts, "reviewSummary.warnings", rawW)
		issues = append(issues, wIssues...)
	}
	return issues
}

func validateC7CompletenessSummary(receipt string, parts []string, raw json.RawMessage) []IntegrityIssue {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
		return []IntegrityIssue{{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "completenessSummary",
			Message:    fmt.Sprintf("%s %s field completenessSummary must be a JSON object", receipt, formatRecordKey(parts)),
		}}
	}
	nullField, issues := checkC6ObjectFields(receipt, parts, "completenessSummary", fields, c7CompletenessSummaryAllowedFields)

	if rawPeriod, ok := fields["period"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "completenessSummary.period",
			Message:    fmt.Sprintf("%s %s missing required field completenessSummary.period", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["period"] {
		var pm map[string]json.RawMessage
		if err := json.Unmarshal(rawPeriod, &pm); err != nil || pm == nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "completenessSummary.period",
				Message:    fmt.Sprintf("%s %s field completenessSummary.period must be a JSON object", receipt, formatRecordKey(parts)),
			})
		} else {
			pmNull, pmIssues := checkC6ObjectFields(receipt, parts, "completenessSummary.period", pm, a1DateRangeAllowedFields)
			issues = append(issues, pmIssues...)
			var fromDate, throughDate string
			fromOK, throughOK := false, false
			if rawFrom, ok := pm["from"]; !ok {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      "completenessSummary.period.from",
					Message:    fmt.Sprintf("%s %s missing required field completenessSummary.period.from", receipt, formatRecordKey(parts)),
				})
			} else if !pmNull["from"] {
				d, iss := validateC6CivilDate(receipt, parts, "completenessSummary.period.from", rawFrom)
				if iss != nil {
					issues = append(issues, *iss)
				} else {
					fromDate = d
					fromOK = true
				}
			}
			if rawThrough, ok := pm["through"]; !ok {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      "completenessSummary.period.through",
					Message:    fmt.Sprintf("%s %s missing required field completenessSummary.period.through", receipt, formatRecordKey(parts)),
				})
			} else if !pmNull["through"] {
				d, iss := validateC6CivilDate(receipt, parts, "completenessSummary.period.through", rawThrough)
				if iss != nil {
					issues = append(issues, *iss)
				} else {
					throughDate = d
					throughOK = true
				}
			}
			if fromOK && throughOK && fromDate > throughDate {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      "completenessSummary.period.through",
					Message:    fmt.Sprintf("%s %s completenessSummary.period.through precedes from", receipt, formatRecordKey(parts)),
				})
			}
		}
	}

	if rawAsOf, ok := fields["asOf"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "completenessSummary.asOf",
			Message:    fmt.Sprintf("%s %s missing required field completenessSummary.asOf", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["asOf"] {
		if _, iss := validateC7CivilDate(receipt, parts, "completenessSummary.asOf", rawAsOf); iss != nil {
			issues = append(issues, *iss)
		}
	}

	var status string
	statusValid := false
	if rawStatus, ok := fields["status"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "completenessSummary.status",
			Message:    fmt.Sprintf("%s %s missing required field completenessSummary.status", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["status"] {
		if err := json.Unmarshal(rawStatus, &status); err != nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "completenessSummary.status",
				Message:    fmt.Sprintf("%s %s field completenessSummary.status must be a string", receipt, formatRecordKey(parts)),
			})
		} else if _, ok := c7CompletenessStatuses[status]; !ok {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "completenessSummary.status",
				Message:    fmt.Sprintf("%s %s has invalid completenessSummary.status %q", receipt, formatRecordKey(parts), status),
			})
		} else {
			statusValid = true
		}
	}

	if rawCR, ok := fields["closeReady"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "completenessSummary.closeReady",
			Message:    fmt.Sprintf("%s %s missing required field completenessSummary.closeReady", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["closeReady"] {
		var closeReady bool
		if err := json.Unmarshal(rawCR, &closeReady); err != nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "completenessSummary.closeReady",
				Message:    fmt.Sprintf("%s %s field completenessSummary.closeReady must be a boolean", receipt, formatRecordKey(parts)),
			})
		} else if statusValid {
			wantCR := status == "complete_reconciled" || status == "complete_with_authorized_exceptions" || status == "policy_excluded"
			if closeReady != wantCR {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      "completenessSummary.closeReady",
					Message:    fmt.Sprintf("%s %s completenessSummary.closeReady must be %t for status %q", receipt, formatRecordKey(parts), wantCR, status),
				})
			}
		}
	}

	if rawSR, ok := fields["strictReconciled"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "completenessSummary.strictReconciled",
			Message:    fmt.Sprintf("%s %s missing required field completenessSummary.strictReconciled", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["strictReconciled"] {
		var strictReconciled bool
		if err := json.Unmarshal(rawSR, &strictReconciled); err != nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "completenessSummary.strictReconciled",
				Message:    fmt.Sprintf("%s %s field completenessSummary.strictReconciled must be a boolean", receipt, formatRecordKey(parts)),
			})
		} else if statusValid {
			wantSR := status == "complete_reconciled"
			if strictReconciled != wantSR {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      "completenessSummary.strictReconciled",
					Message:    fmt.Sprintf("%s %s completenessSummary.strictReconciled must be %t for status %q", receipt, formatRecordKey(parts), wantSR, status),
				})
			}
		}
	}

	for _, countField := range []string{"openBlockingCount", "authorizedCount", "pendingSettlements"} {
		if rawCnt, ok := fields[countField]; !ok {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "completenessSummary." + countField,
				Message:    fmt.Sprintf("%s %s missing required field completenessSummary.%s", receipt, formatRecordKey(parts), countField),
			})
		} else if !nullField[countField] {
			if _, err := parseExactNonNegativeInt64(rawCnt); err != nil {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      "completenessSummary." + countField,
					Message:    fmt.Sprintf("%s %s field completenessSummary.%s must be a non-negative integer", receipt, formatRecordKey(parts), countField),
				})
			}
		}
	}

	if rawRefs, ok := fields["missingCoverageRefs"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "completenessSummary.missingCoverageRefs",
			Message:    fmt.Sprintf("%s %s missing required field completenessSummary.missingCoverageRefs", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["missingCoverageRefs"] {
		var items []json.RawMessage
		if err := json.Unmarshal(rawRefs, &items); err != nil || items == nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "completenessSummary.missingCoverageRefs",
				Message:    fmt.Sprintf("%s %s field completenessSummary.missingCoverageRefs must be a JSON array", receipt, formatRecordKey(parts)),
			})
		} else {
			for i, item := range items {
				var tr string
				if bytes.Equal(bytes.TrimSpace(item), []byte("null")) || json.Unmarshal(item, &tr) != nil {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      fmt.Sprintf("completenessSummary.missingCoverageRefs.%d", i),
						Message:    fmt.Sprintf("%s %s completenessSummary.missingCoverageRefs[%d] must be a string", receipt, formatRecordKey(parts), i),
					})
					continue
				}
				if _, _, err := parseCanonicalA1SourceTargetRef(tr); err != nil {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      fmt.Sprintf("completenessSummary.missingCoverageRefs.%d", i),
						Message:    fmt.Sprintf("%s %s completenessSummary.missingCoverageRefs[%d] invalid: %v", receipt, formatRecordKey(parts), i, err),
					})
				}
			}
		}
	}

	return issues
}

func validateMonthlyClosePayload(receipt string, parts []string, rev int64, rawPayload []byte) []IntegrityIssue {
	var rawFields map[string]json.RawMessage
	if err := json.Unmarshal(rawPayload, &rawFields); err != nil || rawFields == nil {
		return []IntegrityIssue{{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "envelope_json",
			Message:    fmt.Sprintf("invalid %s payload at %s: payload must be a JSON object", receipt, formatRecordKey(parts)),
		}}
	}
	nullField, issues := checkC6ObjectFields(receipt, parts, "", rawFields, c7MonthlyCloseAllowedFields)

	var wantStart, wantEnd string
	monthValid := false
	if rawMonth, ok := rawFields["month"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "month",
			Message:    fmt.Sprintf("%s %s missing required field month", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["month"] {
		var month string
		if err := json.Unmarshal(rawMonth, &month); err != nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "month",
				Message:    fmt.Sprintf("%s %s field month must be a string", receipt, formatRecordKey(parts)),
			})
		} else if month != parts[0] {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "month",
				Message:    fmt.Sprintf("%s %s payload month %q does not match key %q", receipt, formatRecordKey(parts), month, parts[0]),
			})
		} else if s, e, ok := c7MonthBounds(month); !ok {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "month",
				Message:    fmt.Sprintf("%s %s has invalid YYYY-MM month %q", receipt, formatRecordKey(parts), month),
			})
		} else {
			wantStart = s
			wantEnd = e
			monthValid = true
		}
	}

	if rawStart, ok := rawFields["monthStart"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "monthStart",
			Message:    fmt.Sprintf("%s %s missing required field monthStart", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["monthStart"] {
		ms, iss := validateC7CivilDate(receipt, parts, "monthStart", rawStart)
		if iss != nil {
			issues = append(issues, *iss)
		} else if monthValid && ms != wantStart {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "monthStart",
				Message:    fmt.Sprintf("%s %s monthStart %q must be %q", receipt, formatRecordKey(parts), ms, wantStart),
			})
		}
	}

	var monthEnd string
	monthEndOK := false
	if rawEnd, ok := rawFields["monthEnd"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "monthEnd",
			Message:    fmt.Sprintf("%s %s missing required field monthEnd", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["monthEnd"] {
		me, iss := validateC7CivilDate(receipt, parts, "monthEnd", rawEnd)
		if iss != nil {
			issues = append(issues, *iss)
		} else if monthValid && me != wantEnd {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "monthEnd",
				Message:    fmt.Sprintf("%s %s monthEnd %q must be %q", receipt, formatRecordKey(parts), me, wantEnd),
			})
		} else {
			monthEnd = me
			monthEndOK = true
		}
	}

	if rawClosedAsOf, ok := rawFields["closedAsOf"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "closedAsOf",
			Message:    fmt.Sprintf("%s %s missing required field closedAsOf", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["closedAsOf"] {
		ca, iss := validateC7CivilDate(receipt, parts, "closedAsOf", rawClosedAsOf)
		if iss != nil {
			issues = append(issues, *iss)
		} else if monthEndOK && ca < monthEnd {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "closedAsOf",
				Message:    fmt.Sprintf("%s %s closedAsOf %q cannot precede monthEnd %q", receipt, formatRecordKey(parts), ca, monthEnd),
			})
		}
	}

	if rawDigest, ok := rawFields["snapshotDigest"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "snapshotDigest",
			Message:    fmt.Sprintf("%s %s missing required field snapshotDigest", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["snapshotDigest"] {
		var digest string
		if err := json.Unmarshal(rawDigest, &digest); err != nil || !isLowerHex64(digest) {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "snapshotDigest",
				Message:    fmt.Sprintf("%s %s has invalid snapshotDigest", receipt, formatRecordKey(parts)),
			})
		}
	}

	if rawDD, ok := rawFields["domainDigests"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "domainDigests",
			Message:    fmt.Sprintf("%s %s missing required field domainDigests", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["domainDigests"] {
		var ddMap map[string]json.RawMessage
		if err := json.Unmarshal(rawDD, &ddMap); err != nil || ddMap == nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "domainDigests",
				Message:    fmt.Sprintf("%s %s field domainDigests must be a JSON object", receipt, formatRecordKey(parts)),
			})
		} else if len(ddMap) == 0 {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "domainDigests",
				Message:    fmt.Sprintf("%s %s field domainDigests must be non-empty", receipt, formatRecordKey(parts)),
			})
		} else {
			keys := make([]string, 0, len(ddMap))
			for k := range ddMap {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				field := "domainDigests." + k
				if strings.TrimSpace(k) == "" || strings.TrimSpace(k) != k {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      field,
						Message:    fmt.Sprintf("%s %s domainDigests key %q must be nonblank without surrounding whitespace", receipt, formatRecordKey(parts), k),
					})
					continue
				}
				var val string
				if bytes.Equal(bytes.TrimSpace(ddMap[k]), []byte("null")) || json.Unmarshal(ddMap[k], &val) != nil || !isLowerHex64(val) {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      field,
						Message:    fmt.Sprintf("%s %s has invalid domain digest at %s", receipt, formatRecordKey(parts), field),
					})
				}
			}
		}
	}

	if rawGates, ok := rawFields["gates"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "gates",
			Message:    fmt.Sprintf("%s %s missing required field gates", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["gates"] {
		var gateItems []json.RawMessage
		if err := json.Unmarshal(rawGates, &gateItems); err != nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "gates",
				Message:    fmt.Sprintf("%s %s field gates must be an array", receipt, formatRecordKey(parts)),
			})
		} else if len(gateItems) != len(c7CanonicalGateOrder) && len(gateItems) != len(c7CanonicalGateOrder)+1 {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "gates",
				Message:    fmt.Sprintf("%s %s field gates must contain either %d or %d canonical entries", receipt, formatRecordKey(parts), len(c7CanonicalGateOrder), len(c7CanonicalGateOrder)+1),
			})
		} else {
			for i, gRaw := range gateItems {
				gPrefix := fmt.Sprintf("gates[%d]", i)
				if bytes.Equal(bytes.TrimSpace(gRaw), []byte("null")) {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      gPrefix,
						Message:    fmt.Sprintf("%s %s field %s must not be null", receipt, formatRecordKey(parts), gPrefix),
					})
					continue
				}
				var gf map[string]json.RawMessage
				if err := json.Unmarshal(gRaw, &gf); err != nil || gf == nil {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      gPrefix,
						Message:    fmt.Sprintf("%s %s field %s must be a JSON object", receipt, formatRecordKey(parts), gPrefix),
					})
					continue
				}
				gfNull, gfIssues := checkC6ObjectFields(receipt, parts, gPrefix, gf, c7MonthlyCloseGateAllowedFields)
				issues = append(issues, gfIssues...)

				wantCode := c7MonthlyCloseGateFinancialCompleteness
				if i < len(c7CanonicalGateOrder) {
					wantCode = c7CanonicalGateOrder[i]
				}
				if rawCode, ok := gf["code"]; !ok {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      gPrefix + ".code",
						Message:    fmt.Sprintf("%s %s missing required field %s.code", receipt, formatRecordKey(parts), gPrefix),
					})
				} else if !gfNull["code"] {
					var code string
					if err := json.Unmarshal(rawCode, &code); err != nil || code != wantCode {
						issues = append(issues, IntegrityIssue{
							Code:       "invalid_json",
							Collection: receipt,
							Key:        parts,
							Field:      gPrefix + ".code",
							Message:    fmt.Sprintf("%s %s expected canonical gate %q at %s.code", receipt, formatRecordKey(parts), wantCode, gPrefix),
						})
					}
				}

				if rawBlocking, ok := gf["blocking"]; !ok {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      gPrefix + ".blocking",
						Message:    fmt.Sprintf("%s %s missing required field %s.blocking", receipt, formatRecordKey(parts), gPrefix),
					})
				} else if !gfNull["blocking"] {
					var blocking bool
					if err := json.Unmarshal(rawBlocking, &blocking); err != nil {
						issues = append(issues, IntegrityIssue{
							Code:       "invalid_json",
							Collection: receipt,
							Key:        parts,
							Field:      gPrefix + ".blocking",
							Message:    fmt.Sprintf("%s %s field %s.blocking must be a boolean", receipt, formatRecordKey(parts), gPrefix),
						})
					} else if i < len(c7CanonicalGateOrder) {
						wantBlocking := i < 4
						if blocking != wantBlocking {
							issues = append(issues, IntegrityIssue{
								Code:       "invalid_json",
								Collection: receipt,
								Key:        parts,
								Field:      gPrefix + ".blocking",
								Message:    fmt.Sprintf("%s %s gate %s must have blocking=%t", receipt, formatRecordKey(parts), wantCode, wantBlocking),
							})
						}
					}
				}

				if rawSt, ok := gf["status"]; !ok {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      gPrefix + ".status",
						Message:    fmt.Sprintf("%s %s missing required field %s.status", receipt, formatRecordKey(parts), gPrefix),
					})
				} else if !gfNull["status"] {
					var st string
					if err := json.Unmarshal(rawSt, &st); err != nil ||
						(st != "pass" && st != "fail" && st != "warn" && st != "not_applicable") {
						issues = append(issues, IntegrityIssue{
							Code:       "invalid_json",
							Collection: receipt,
							Key:        parts,
							Field:      gPrefix + ".status",
							Message:    fmt.Sprintf("%s %s has invalid %s.status", receipt, formatRecordKey(parts), gPrefix),
						})
					}
				}

				if rawMsg, ok := gf["message"]; !ok {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      gPrefix + ".message",
						Message:    fmt.Sprintf("%s %s missing required field %s.message", receipt, formatRecordKey(parts), gPrefix),
					})
				} else if !gfNull["message"] {
					var msg string
					if err := json.Unmarshal(rawMsg, &msg); err != nil || strings.TrimSpace(msg) == "" {
						issues = append(issues, IntegrityIssue{
							Code:       "invalid_json",
							Collection: receipt,
							Key:        parts,
							Field:      gPrefix + ".message",
							Message:    fmt.Sprintf("%s %s field %s.message must be nonblank", receipt, formatRecordKey(parts), gPrefix),
						})
					}
				}

				if rawDetails, ok := gf["details"]; ok && !gfNull["details"] {
					_, dIssues := validateC7StringSlice(receipt, parts, gPrefix+".details", rawDetails)
					issues = append(issues, dIssues...)
				}
			}
		}
	}

	if rawBS, ok := rawFields["balanceSheet"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "balanceSheet",
			Message:    fmt.Sprintf("%s %s missing required field balanceSheet", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["balanceSheet"] {
		bsWantEnd := ""
		if monthEndOK {
			bsWantEnd = monthEnd
		} else if monthValid {
			bsWantEnd = wantEnd
		}
		issues = append(issues, validateC7BalanceSheet(receipt, parts, bsWantEnd, rawBS)...)
	}

	if rawSweep, ok := rawFields["sweepSummary"]; ok && !nullField["sweepSummary"] {
		issues = append(issues, validateC7SweepSummary(receipt, parts, rawSweep)...)
	}
	if rawMandate, ok := rawFields["mandateSummary"]; ok && !nullField["mandateSummary"] {
		issues = append(issues, validateC7MandateSummary(receipt, parts, rawMandate)...)
	}
	if rawReview, ok := rawFields["reviewSummary"]; ok && !nullField["reviewSummary"] {
		issues = append(issues, validateC7ReviewSummary(receipt, parts, rawReview)...)
	}
	if rawCompleteness, ok := rawFields["completenessSummary"]; ok && !nullField["completenessSummary"] {
		issues = append(issues, validateC7CompletenessSummary(receipt, parts, rawCompleteness)...)
	}

	rawRestatement, hasRestatement := rawFields["restatement"]
	switch {
	case rev == 1 && hasRestatement:
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "restatement",
			Message:    fmt.Sprintf("%s %s revision 1 monthly close must not include restatement metadata", receipt, formatRecordKey(parts)),
		})
	case rev >= 2 && (!hasRestatement || nullField["restatement"]):
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "restatement",
			Message:    fmt.Sprintf("%s %s revision %d monthly close requires restatement metadata", receipt, formatRecordKey(parts), rev),
		})
	case rev >= 2 && hasRestatement && !nullField["restatement"]:
		issues = append(issues, validateC7MonthlyCloseRestatement(receipt, parts, rev, parts[0], monthValid, rawRestatement)...)
	}

	if rawNotes, ok := rawFields["notes"]; ok && !nullField["notes"] {
		var notes string
		if err := json.Unmarshal(rawNotes, &notes); err != nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "notes",
				Message:    fmt.Sprintf("%s %s field notes must be a string", receipt, formatRecordKey(parts)),
			})
		} else if !utf8.ValidString(notes) || len(notes) > 2048 {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "notes",
				Message:    fmt.Sprintf("%s %s has invalid notes", receipt, formatRecordKey(parts)),
			})
		} else {
			for _, r := range notes {
				if unicode.IsControl(r) && r != '\n' && r != '\t' {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      "notes",
						Message:    fmt.Sprintf("%s %s notes must not contain control characters other than newline and tab", receipt, formatRecordKey(parts)),
					})
					break
				}
			}
		}
	}

	return issues
}

func validateC7MonthlyCloseRestatement(receipt string, parts []string, rev int64, month string, monthValid bool, raw []byte) []IntegrityIssue {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
		return []IntegrityIssue{{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "restatement",
			Message:    fmt.Sprintf("%s %s field restatement must be a JSON object", receipt, formatRecordKey(parts)),
		}}
	}
	nullField, issues := checkC6ObjectFields(receipt, parts, "restatement", fields, c7MonthlyCloseRestatementAllowedFields)

	if rawPriorRev, ok := fields["priorRevision"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "restatement.priorRevision",
			Message:    fmt.Sprintf("%s %s missing required field restatement.priorRevision", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["priorRevision"] {
		var priorRevStr string
		if err := json.Unmarshal(rawPriorRev, &priorRevStr); err != nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "restatement.priorRevision",
				Message:    fmt.Sprintf("%s %s field restatement.priorRevision must be a string", receipt, formatRecordKey(parts)),
			})
		} else if parsed, err := ParseCanonicalRevision(priorRevStr); err != nil || parsed != rev-1 {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "restatement.priorRevision",
				Message:    fmt.Sprintf("%s %s restatement.priorRevision %q must equal %d", receipt, formatRecordKey(parts), priorRevStr, rev-1),
			})
		}
	}

	if rawPriorDigest, ok := fields["priorSnapshotDigest"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "restatement.priorSnapshotDigest",
			Message:    fmt.Sprintf("%s %s missing required field restatement.priorSnapshotDigest", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["priorSnapshotDigest"] {
		var digest string
		if err := json.Unmarshal(rawPriorDigest, &digest); err != nil || !isLowerHex64(digest) {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "restatement.priorSnapshotDigest",
				Message:    fmt.Sprintf("%s %s has invalid restatement.priorSnapshotDigest", receipt, formatRecordKey(parts)),
			})
		}
	}

	var triggerMonth string
	triggerValid := false
	if rawTrigger, ok := fields["triggerMonth"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "restatement.triggerMonth",
			Message:    fmt.Sprintf("%s %s missing required field restatement.triggerMonth", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["triggerMonth"] {
		if err := json.Unmarshal(rawTrigger, &triggerMonth); err != nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "restatement.triggerMonth",
				Message:    fmt.Sprintf("%s %s field restatement.triggerMonth must be a string", receipt, formatRecordKey(parts)),
			})
		} else if _, _, ok := c7MonthBounds(triggerMonth); !ok {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "restatement.triggerMonth",
				Message:    fmt.Sprintf("%s %s has invalid YYYY-MM restatement.triggerMonth %q", receipt, formatRecordKey(parts), triggerMonth),
			})
		} else if monthValid && triggerMonth > month {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "restatement.triggerMonth",
				Message:    fmt.Sprintf("%s %s restatement.triggerMonth %q cannot exceed month %q", receipt, formatRecordKey(parts), triggerMonth, month),
			})
		} else {
			triggerValid = true
		}
	}

	if rawCascaded, ok := fields["cascaded"]; ok && !nullField["cascaded"] {
		var cascaded bool
		if err := json.Unmarshal(rawCascaded, &cascaded); err != nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "restatement.cascaded",
				Message:    fmt.Sprintf("%s %s field restatement.cascaded must be a boolean", receipt, formatRecordKey(parts)),
			})
		} else if monthValid && triggerValid && cascaded != (triggerMonth < month) {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "restatement.cascaded",
				Message:    fmt.Sprintf("%s %s restatement.cascaded must be %t when triggerMonth is %q and month is %q", receipt, formatRecordKey(parts), triggerMonth < month, triggerMonth, month),
			})
		}
	} else if monthValid && triggerValid && triggerMonth < month {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "restatement.cascaded",
			Message:    fmt.Sprintf("%s %s restatement.cascaded must be true when triggerMonth %q precedes month %q", receipt, formatRecordKey(parts), triggerMonth, month),
		})
	}

	if rawReason, ok := fields["reason"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "restatement.reason",
			Message:    fmt.Sprintf("%s %s missing required field restatement.reason", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["reason"] {
		var reason string
		if err := json.Unmarshal(rawReason, &reason); err != nil || !utf8.ValidString(reason) || strings.TrimSpace(reason) == "" || len(reason) > 2048 {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "restatement.reason",
				Message:    fmt.Sprintf("%s %s has invalid restatement.reason", receipt, formatRecordKey(parts)),
			})
		}
	}

	for _, balField := range []struct {
		name        string
		nonNegative bool
	}{
		{"grossAccountDelta", true},
		{"netWorthDelta", false},
		{"aggregateMaterialityImpact", true},
	} {
		rawBal, ok := fields[balField.name]
		if !ok {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "restatement." + balField.name,
				Message:    fmt.Sprintf("%s %s missing required field restatement.%s", receipt, formatRecordKey(parts), balField.name),
			})
			continue
		}
		if nullField[balField.name] {
			continue
		}
		cents, known, err := parseStoredBalance(rawBal)
		if err != nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "restatement." + balField.name,
				Message:    fmt.Sprintf("%s %s has invalid restatement.%s: %v", receipt, formatRecordKey(parts), balField.name, err),
			})
			continue
		}
		if balField.nonNegative && known && cents < 0 {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "restatement." + balField.name,
				Message:    fmt.Sprintf("%s %s restatement.%s must be nonnegative", receipt, formatRecordKey(parts), balField.name),
			})
		}
	}

	if rawMode, ok := fields["authorizationMode"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "restatement.authorizationMode",
			Message:    fmt.Sprintf("%s %s missing required field restatement.authorizationMode", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["authorizationMode"] {
		var mode string
		if err := json.Unmarshal(rawMode, &mode); err != nil || (mode != "explicit_approval" && mode != "standing_auth") {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "restatement.authorizationMode",
				Message:    fmt.Sprintf("%s %s restatement.authorizationMode must be explicit_approval or standing_auth", receipt, formatRecordKey(parts)),
			})
		} else if mode == "explicit_approval" {
			if rawApp, ok := fields["approvedBy"]; !ok || nullField["approvedBy"] {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      "restatement.approvedBy",
					Message:    fmt.Sprintf("%s %s explicit_approval restatement requires non-empty approvedBy", receipt, formatRecordKey(parts)),
				})
			} else if vals, sIssues := validateC7StringSlice(receipt, parts, "restatement.approvedBy", rawApp); len(sIssues) > 0 {
				issues = append(issues, sIssues...)
			} else if len(vals) == 0 {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      "restatement.approvedBy",
					Message:    fmt.Sprintf("%s %s explicit_approval restatement requires non-empty approvedBy", receipt, formatRecordKey(parts)),
				})
			}
			for _, saField := range []string{"standingAuthGrantId", "standingAuthActorId", "standingAuthUsageId"} {
				if _, exists := fields[saField]; exists {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      "restatement." + saField,
						Message:    fmt.Sprintf("%s %s explicit_approval restatement must omit %s", receipt, formatRecordKey(parts), saField),
					})
				}
			}
		} else {
			if _, exists := fields["approvedBy"]; exists {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      "restatement.approvedBy",
					Message:    fmt.Sprintf("%s %s standing_auth restatement must omit approvedBy", receipt, formatRecordKey(parts)),
				})
			}
			for _, saField := range []string{"standingAuthGrantId", "standingAuthActorId", "standingAuthUsageId"} {
				rawVal, exists := fields[saField]
				if !exists || nullField[saField] {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      "restatement." + saField,
						Message:    fmt.Sprintf("%s %s standing_auth restatement requires %s", receipt, formatRecordKey(parts), saField),
					})
					continue
				}
				var s string
				if err := json.Unmarshal(rawVal, &s); err != nil || strings.TrimSpace(s) == "" {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      "restatement." + saField,
						Message:    fmt.Sprintf("%s %s restatement.%s must be a nonblank string", receipt, formatRecordKey(parts), saField),
					})
				}
			}
		}
	}

	if rawRefs, ok := fields["supportingEvidenceRefs"]; ok && !nullField["supportingEvidenceRefs"] {
		_, rIssues := validateC7StringSlice(receipt, parts, "restatement.supportingEvidenceRefs", rawRefs)
		issues = append(issues, rIssues...)
	}

	return issues
}

func formatRecordKey(parts []string) string {
	return "[" + strings.Join(parts, "/") + "]"
}

type integrityError struct {
	msg   string
	cause error
}

func (e integrityError) Error() string { return e.msg }
func (e integrityError) Unwrap() error { return e.cause }

func formatIntegrityError(issues []IntegrityIssue) error {
	var msg string
	if len(issues) == 1 {
		msg = fmt.Sprintf("household integrity check failed: %s", issues[0].Message)
	} else {
		msg = fmt.Sprintf("household integrity check failed (%d issues; first: %s)", len(issues), issues[0].Message)
	}
	for _, issue := range issues {
		if strings.Contains(issue.Message, "unsupported schemaVersion ") {
			return integrityError{msg: msg, cause: ErrUnsupportedSchemaVersion}
		}
	}
	return errors.New(msg)
}

func VerifyStore(ctx context.Context, target string) (Verification, error) {
	report := Verification{Path: Display(target), Records: map[string]int64{}}
	var issues []IntegrityIssue
	err := InspectRecords(ctx, target, func(r Reader, v int) error {
		report.SchemaVersion = v
		records, found, err := VerifyReader(r, v)
		if err != nil {
			return err
		}
		report.Records = records
		issues = found
		return nil
	})
	if err != nil {
		return report, err
	}
	if len(issues) > 0 {
		return report, formatIntegrityError(issues)
	}
	return report, nil
}

// Copy transfers one committed snapshot into a logically empty target. A failed
// copy leaves the target's previous financial records unchanged.
func Copy(ctx context.Context, source, dest string) error {
	if dest == "" {
		return errors.New("supply a destination household")
	}
	if Target(source) == dest {
		return errors.New("source and destination are the same household")
	}
	if Scheme(source) == "" && Scheme(dest) == "" {
		a, err := Path(source)
		if err != nil {
			return err
		}
		b, err := filepath.Abs(dest)
		if err != nil {
			return err
		}
		src, _ := os.Stat(a)
		dst, _ := os.Stat(b)
		if a == b || src != nil && dst != nil && os.SameFile(src, dst) {
			return errors.New("source and destination are the same household")
		}
	}
	return InspectRecords(ctx, source, func(r Reader, version int) error {
		// Validate both halves of the authorization ledger and ClosePolicy in
		// the same committed snapshot that will supply the rows below.
		_, issues, err := verifyCollections(r, version, append(append([]collection{}, standingAuthCollections...), closePolicyCollections...))
		if err != nil {
			return err
		}
		if len(issues) > 0 {
			return formatIntegrityError(issues)
		}
		dst, err := OpenStore(ctx, dest)
		if err != nil {
			return err
		}
		defer dst.Close()
		return dst.Update(ctx, func(w Writer) error {
			for _, c := range collections {
				name := c.name
				if name == "start" {
					continue
				}
				rows, err := w.Scan("v1/"+name, ScanOptions{Limit: 1})
				if err != nil {
					return err
				}
				if len(rows) > 0 {
					return errors.New("destination already contains household records")
				}
			}
			for _, c := range collections {
				name := c.name
				if version < c.since {
					continue
				}
				err := walk(r, name, func(row Record) error {
					if err := ctx.Err(); err != nil {
						return err
					}
					if err := w.Put(K(name, row.Parts...), row.Value); err != nil {
						return fmt.Errorf("copy %s: %w", name, err)
					}
					return nil
				})
				if err != nil {
					return err
				}
			}
			return nil
		})
	})
}

func walk(r Reader, name string, visit func(Record) error) error {
	options := ScanOptions{Limit: 128}
	for {
		rows, err := r.Scan("v1/"+name, options)
		if err != nil {
			return err
		}
		for _, row := range rows {
			if err := visit(row); err != nil {
				return err
			}
		}
		if len(rows) < options.Limit {
			return nil
		}
		options.After = rows[len(rows)-1].Parts
	}
}
