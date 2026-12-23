package storage

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	c10MaxNameBytes                 = 160
	c10MaxNotesBytes                = 1024
	c10MaxSourceRefBytes            = 128
	c10MaxLinkIDBytes               = 128
	c10MaxFundingSources            = 32
	c10MaxPriorityRank              = 1000
	c10MaxOccurrenceCount           = 1200
	c10MinInflationBps              = -500
	c10MaxInflationBps              = 2000
	c10MaxDelayMonths               = 360
	c10MinAllocationBps             = 1
	c10MaxAllocationBps             = 10000
	c10MinReturnBps                 = -2000
	c10MaxReturnBps                 = 3000
	c10MaxSurvivorFactorBps         = 20000
	c10MaxEffectiveTaxRateBps       = 6000
	c10MaxAssumptionAgeDays         = 730
	c10MaxObservationAgeDays        = 365
	c10MaxHorizonMonths             = 720
	c10MaxGoalUSDCents        int64 = 100_000_000_000
	c10BudgetCashRef                = "household-cash"
)

var (
	c10GoalAllowedFields = map[string]struct{}{
		"id": {}, "name": {}, "category": {}, "status": {},
		"supersededByGoalId": {}, "priority": {}, "priorityRank": {},
		"cadence": {}, "recurrence": {}, "targetAmount": {},
		"targetAmountBasis": {}, "inflationReferenceDate": {},
		"targetDate": {}, "targetDateRange": {}, "flexibility": {},
		"ownerEntityIds": {}, "beneficiaryEntityIds": {}, "fundingSources": {},
		"manualProgressOverride": {}, "dependsOnGoalIds": {},
		"linkedScenarioId": {}, "linkedSinkingFundBillId": {}, "notes": {},
	}
	c10GoalRecurrenceAllowedFields = map[string]struct{}{
		"frequency": {}, "occurrenceCount": {}, "annualInflationBps": {},
	}
	c10GoalDateRangeAllowedFields = map[string]struct{}{
		"earliest": {}, "latest": {},
	}
	c10GoalFlexibilityAllowedFields = map[string]struct{}{
		"amountFlexibility": {}, "minAcceptableAmount": {},
		"timingFlexibility": {}, "maxDelayMonths": {},
	}
	c10GoalFundingSourceAllowedFields = map[string]struct{}{
		"sourceKind": {}, "sourceRef": {}, "allocationBps": {},
		"plannedMonthlyContribution": {}, "expectedAnnualReturnBps": {},
		"overrideBalance": {},
	}
	c10GoalManualProgressAllowedFields = map[string]struct{}{
		"amount": {}, "asOf": {},
	}

	c10LifeEventAllowedFields = map[string]struct{}{
		"id": {}, "name": {}, "kind": {}, "status": {},
		"eventDate": {}, "endDate": {}, "affectedEntityIds": {},
		"affectedGoalIds": {}, "impacts": {}, "investMapping": {}, "notes": {},
	}
	c10LifeEventImpactsAllowedFields = map[string]struct{}{
		"monthlyIncomeDelta": {}, "monthlyExpenseDelta": {},
		"oneTimeCashFlow": {}, "oneTimeTaxImpact": {},
		"taxTreatment": {}, "assetValuationDelta": {},
		"liabilityPrincipalDelta": {}, "liabilityMonthlyPaymentDelta": {},
		"taxFilingStatusAfter": {},
	}
	c10LifeEventInvestMappingAllowedFields = map[string]struct{}{
		"earnerIndex": {}, "newAnnualSalary": {}, "survivorSpendingFactorBps": {},
		"lifeInsuranceLumpSum": {}, "ssSurvivorAnnualBenefit": {},
		"ltdAnnualBenefit": {}, "ltdIsTaxable": {},
	}

	c10BaselinePlanAllowedFields = map[string]struct{}{
		"id": {}, "name": {}, "status": {}, "bindings": {}, "assumptions": {}, "notes": {},
	}
	c10BaselineBindingsAllowedFields = map[string]struct{}{
		"scenarioId": {}, "budgetCashMode": {},
		"bindAllActiveInvestmentAccounts": {}, "investmentAccountIds": {},
		"bindAllActiveLoans": {}, "lenderLoanIds": {},
		"bindAllActiveProperties": {}, "realEstatePropertyIds": {},
		"bindAllActiveOtherAssets": {}, "otherAssetIds": {},
		"bindAllActiveGoals": {}, "goalIds": {},
		"bindAllPlannedLifeEvents": {}, "lifeEventIds": {},
		"incomeSource": {}, "expenseSource": {},
	}
	c10BaselineAssumptionsAllowedFields = map[string]struct{}{
		"assumptionsReviewedAt": {}, "maxAssumptionAgeDays": {}, "maxObservationAgeDays": {},
		"horizonMonths": {}, "inflationBps": {}, "expectedReturnsBps": {},
		"assumedMonthlyIncome": {}, "assumedMonthlyExpenses": {},
		"assumedMonthlyDebtService": {}, "assumedMonthlySavingsCapacity": {},
		"effectiveTaxRateBps": {}, "filingStatus": {},
	}
	c10BaselineReturnsAllowedFields = map[string]struct{}{
		"cashBps": {}, "taxableBrokerageBps": {}, "taxDeferredBps": {},
		"taxFreeRothBps": {}, "education529Bps": {}, "realEstateAppreciationBps": {},
	}
)

func parseExactSignedInt64(raw json.RawMessage) (int64, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return 0, errors.New("integer value is empty")
	}
	start := 0
	if trimmed[0] == '-' {
		start = 1
		if len(trimmed) == 1 {
			return 0, errors.New("invalid integer token")
		}
	}
	if len(trimmed)-start > 1 && trimmed[start] == '0' {
		return 0, errors.New("integer must not have leading zeros")
	}
	if start == 1 && len(trimmed) == 2 && trimmed[1] == '0' {
		return 0, errors.New("negative zero is not a canonical integer")
	}
	for i := start; i < len(trimmed); i++ {
		if trimmed[i] < '0' || trimmed[i] > '9' {
			return 0, errors.New("expected an exact JSON integer")
		}
	}
	return strconv.ParseInt(string(trimmed), 10, 64)
}

func validateC10BoundedInt(receipt string, parts []string, field string, raw json.RawMessage, min, max int64) (int64, *IntegrityIssue) {
	v, err := parseExactSignedInt64(raw)
	if err != nil {
		return 0, &IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      field,
			Message:    fmt.Sprintf("%s %s field %s must be an integer: %v", receipt, formatRecordKey(parts), field, err),
		}
	}
	if v < min || v > max {
		return 0, &IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      field,
			Message:    fmt.Sprintf("%s %s field %s (%d) out of range [%d, %d]", receipt, formatRecordKey(parts), field, v, min, max),
		}
	}
	return v, nil
}

func validateC10NonNegUSD(receipt string, parts []string, field string, raw json.RawMessage, maxCents int64) (int64, *IntegrityIssue) {
	cents, err := parseStoredSignedUSD(raw)
	if err != nil {
		return 0, &IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      field,
			Message:    fmt.Sprintf("%s %s invalid %s: %v", receipt, formatRecordKey(parts), field, err),
		}
	}
	if cents < 0 || (maxCents > 0 && cents > maxCents) {
		return 0, &IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      field,
			Message:    fmt.Sprintf("%s %s field %s cents (%d) out of allowed range", receipt, formatRecordKey(parts), field, cents),
		}
	}
	return cents, nil
}

func validateC10IDAndKey(receipt string, parts []string, rawFields map[string]json.RawMessage, nullField map[string]bool) (string, []IntegrityIssue) {
	var issues []IntegrityIssue
	rawID, ok := rawFields["id"]
	if !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "id",
			Message:    fmt.Sprintf("%s %s missing required field id", receipt, formatRecordKey(parts)),
		})
		return "", issues
	}
	if nullField["id"] {
		return "", issues
	}
	var id string
	if err := json.Unmarshal(rawID, &id); err != nil || !isValidC6RecordID(id) {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "id",
			Message:    fmt.Sprintf("%s %s has invalid id", receipt, formatRecordKey(parts)),
		})
		return "", issues
	}
	if len(parts) > 0 && id != parts[0] {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "id",
			Message:    fmt.Sprintf("%s %s payload id %q does not match key %q", receipt, formatRecordKey(parts), id, parts[0]),
		})
	}
	return id, issues
}

func validateC10Name(receipt string, parts []string, rawFields map[string]json.RawMessage, nullField map[string]bool) []IntegrityIssue {
	rawName, ok := rawFields["name"]
	if !ok {
		return []IntegrityIssue{{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "name",
			Message:    fmt.Sprintf("%s %s missing required field name", receipt, formatRecordKey(parts)),
		}}
	}
	if nullField["name"] {
		return nil
	}
	if iss := validateC6TextField(receipt, parts, "name", rawName, c10MaxNameBytes); iss != nil {
		return []IntegrityIssue{*iss}
	}
	return nil
}

func validateC10Notes(receipt string, parts []string, rawFields map[string]json.RawMessage, nullField map[string]bool) []IntegrityIssue {
	rawNotes, ok := rawFields["notes"]
	if !ok || nullField["notes"] {
		return nil
	}
	var notes string
	if err := json.Unmarshal(rawNotes, &notes); err != nil || !isValidA1MultilineNote(notes, c10MaxNotesBytes) {
		return []IntegrityIssue{{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "notes",
			Message:    fmt.Sprintf("%s %s has invalid notes", receipt, formatRecordKey(parts)),
		}}
	}
	return nil
}

func validateC10UniqueStringSlice(
	receipt string,
	parts []string,
	field string,
	raw json.RawMessage,
	validItem func(string) bool,
	selfDisallow string,
) []IntegrityIssue {
	items, issues := validateC7StringSlice(receipt, parts, field, raw)
	seen := make(map[string]struct{}, len(items))
	for i, item := range items {
		itemField := fmt.Sprintf("%s[%d]", field, i)
		if !validItem(item) {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      itemField,
				Message:    fmt.Sprintf("%s %s has invalid %s value %q", receipt, formatRecordKey(parts), itemField, item),
			})
			continue
		}
		if selfDisallow != "" && item == selfDisallow {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      itemField,
				Message:    fmt.Sprintf("%s %s field %s cannot reference itself (%q)", receipt, formatRecordKey(parts), itemField, item),
			})
			continue
		}
		if _, dup := seen[item]; dup {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      itemField,
				Message:    fmt.Sprintf("%s %s has duplicate %s value %q", receipt, formatRecordKey(parts), field, item),
			})
			continue
		}
		seen[item] = struct{}{}
	}
	return issues
}

func isValidC10FilingStatus(s string) bool {
	switch s {
	case "", "single", "married_joint", "married_separate", "head_of_household", "qualifying_surviving_spouse":
		return true
	default:
		return false
	}
}

func isValidC10GoalCategory(c string) bool {
	switch c {
	case "retirement", "education", "home_purchase", "emergency_reserve",
		"gifts_multigenerational", "debt_repayment", "family_support", "discretionary":
		return true
	default:
		return false
	}
}

func isValidC10GoalStatus(s string) bool {
	switch s {
	case "active", "completed", "deferred", "canceled", "superseded":
		return true
	default:
		return false
	}
}

func isValidC10GoalPriority(p string) bool {
	switch p {
	case "essential", "important", "aspirational":
		return true
	default:
		return false
	}
}

func isValidC10GoalFundingSourceKind(k string) bool {
	switch k {
	case "investment_account", "budget_cash", "envelope", "sinking_fund_bill",
		"real_estate_equity", "other_asset", "dedicated_cash_override":
		return true
	default:
		return false
	}
}

func isValidC10SourceRef(kind, ref string) bool {
	if kind == "budget_cash" {
		return ref == c10BudgetCashRef
	}
	return ref != "" && utf8.ValidString(ref) && strings.TrimSpace(ref) == ref &&
		strings.IndexFunc(ref, unicode.IsControl) < 0 && len(ref) <= c10MaxSourceRefBytes
}

func isValidC10LifeEventKind(k string) bool {
	switch k {
	case "birth_adoption", "employment_change", "parental_leave", "relocation",
		"property_purchase", "property_sale", "retirement", "marriage_separation",
		"inheritance", "member_death", "disability_ltc_shock":
		return true
	default:
		return false
	}
}

func isValidC10LifeEventStatus(s string) bool {
	switch s {
	case "planned", "hypothetical", "occurred", "canceled":
		return true
	default:
		return false
	}
}

func isValidC10TaxTreatment(t string) bool {
	switch t {
	case "not_applicable", "tax_exempt", "ordinary_income", "capital_gain", "unknown":
		return true
	default:
		return false
	}
}

func validateHouseholdGoalPayload(receipt string, parts []string, rawPayload []byte) []IntegrityIssue {
	var rawFields map[string]json.RawMessage
	if err := json.Unmarshal(rawPayload, &rawFields); err != nil || rawFields == nil {
		return []IntegrityIssue{{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "payload",
			Message:    fmt.Sprintf("%s %s payload must be a JSON object", receipt, formatRecordKey(parts)),
		}}
	}
	nullField, issues := checkC6ObjectFields(receipt, parts, "", rawFields, c10GoalAllowedFields)

	id, idIssues := validateC10IDAndKey(receipt, parts, rawFields, nullField)
	issues = append(issues, idIssues...)
	issues = append(issues, validateC10Name(receipt, parts, rawFields, nullField)...)

	if rawCat, ok := rawFields["category"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code: "invalid_json", Collection: receipt, Key: parts, Field: "category",
			Message: fmt.Sprintf("%s %s missing required field category", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["category"] {
		var cat string
		if err := json.Unmarshal(rawCat, &cat); err != nil || !isValidC10GoalCategory(cat) {
			issues = append(issues, IntegrityIssue{
				Code: "invalid_json", Collection: receipt, Key: parts, Field: "category",
				Message: fmt.Sprintf("%s %s has invalid category", receipt, formatRecordKey(parts)),
			})
		}
	}

	var status string
	if rawStatus, ok := rawFields["status"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code: "invalid_json", Collection: receipt, Key: parts, Field: "status",
			Message: fmt.Sprintf("%s %s missing required field status", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["status"] {
		if err := json.Unmarshal(rawStatus, &status); err != nil || !isValidC10GoalStatus(status) {
			issues = append(issues, IntegrityIssue{
				Code: "invalid_json", Collection: receipt, Key: parts, Field: "status",
				Message: fmt.Sprintf("%s %s has invalid status", receipt, formatRecordKey(parts)),
			})
		}
	}

	if rawSup, ok := rawFields["supersededByGoalId"]; ok && !nullField["supersededByGoalId"] {
		var sup string
		if err := json.Unmarshal(rawSup, &sup); err != nil || !isValidC6RecordID(sup) {
			issues = append(issues, IntegrityIssue{
				Code: "invalid_json", Collection: receipt, Key: parts, Field: "supersededByGoalId",
				Message: fmt.Sprintf("%s %s has invalid supersededByGoalId", receipt, formatRecordKey(parts)),
			})
		} else {
			if status != "" && status != "superseded" {
				issues = append(issues, IntegrityIssue{
					Code: "invalid_json", Collection: receipt, Key: parts, Field: "supersededByGoalId",
					Message: fmt.Sprintf("%s %s supersededByGoalId is only permitted when status is superseded", receipt, formatRecordKey(parts)),
				})
			}
			if id != "" && sup == id {
				issues = append(issues, IntegrityIssue{
					Code: "invalid_json", Collection: receipt, Key: parts, Field: "supersededByGoalId",
					Message: fmt.Sprintf("%s %s supersededByGoalId cannot equal id", receipt, formatRecordKey(parts)),
				})
			}
		}
	}

	if rawPrio, ok := rawFields["priority"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code: "invalid_json", Collection: receipt, Key: parts, Field: "priority",
			Message: fmt.Sprintf("%s %s missing required field priority", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["priority"] {
		var prio string
		if err := json.Unmarshal(rawPrio, &prio); err != nil || !isValidC10GoalPriority(prio) {
			issues = append(issues, IntegrityIssue{
				Code: "invalid_json", Collection: receipt, Key: parts, Field: "priority",
				Message: fmt.Sprintf("%s %s has invalid priority", receipt, formatRecordKey(parts)),
			})
		}
	}

	if rawRank, ok := rawFields["priorityRank"]; ok && !nullField["priorityRank"] {
		if _, iss := validateC10BoundedInt(receipt, parts, "priorityRank", rawRank, 0, c10MaxPriorityRank); iss != nil {
			issues = append(issues, *iss)
		}
	}

	var cadence string
	if rawCad, ok := rawFields["cadence"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code: "invalid_json", Collection: receipt, Key: parts, Field: "cadence",
			Message: fmt.Sprintf("%s %s missing required field cadence", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["cadence"] {
		if err := json.Unmarshal(rawCad, &cadence); err != nil || (cadence != "one_time" && cadence != "recurring") {
			issues = append(issues, IntegrityIssue{
				Code: "invalid_json", Collection: receipt, Key: parts, Field: "cadence",
				Message: fmt.Sprintf("%s %s has invalid cadence", receipt, formatRecordKey(parts)),
			})
		}
	}

	rawRec, hasRec := rawFields["recurrence"]
	switch cadence {
	case "recurring":
		if !hasRec {
			issues = append(issues, IntegrityIssue{
				Code: "invalid_json", Collection: receipt, Key: parts, Field: "recurrence",
				Message: fmt.Sprintf("%s %s recurrence is required when cadence is recurring", receipt, formatRecordKey(parts)),
			})
		} else if !nullField["recurrence"] {
			issues = append(issues, validateC10GoalRecurrence(receipt, parts, rawRec)...)
		}
	case "one_time":
		if hasRec && !nullField["recurrence"] {
			issues = append(issues, IntegrityIssue{
				Code: "invalid_json", Collection: receipt, Key: parts, Field: "recurrence",
				Message: fmt.Sprintf("%s %s recurrence is forbidden when cadence is one_time", receipt, formatRecordKey(parts)),
			})
		}
	default:
		if hasRec && !nullField["recurrence"] {
			issues = append(issues, validateC10GoalRecurrence(receipt, parts, rawRec)...)
		}
	}

	var targetCents int64
	targetKnown := false
	if rawTarget, ok := rawFields["targetAmount"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code: "invalid_json", Collection: receipt, Key: parts, Field: "targetAmount",
			Message: fmt.Sprintf("%s %s missing required field targetAmount", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["targetAmount"] {
		cents, known, err := parseStoredBalance(rawTarget)
		if err != nil {
			issues = append(issues, IntegrityIssue{
				Code: "invalid_json", Collection: receipt, Key: parts, Field: "targetAmount",
				Message: fmt.Sprintf("%s %s invalid targetAmount: %v", receipt, formatRecordKey(parts), err),
			})
		} else if known {
			if cents < 0 || cents > c10MaxGoalUSDCents {
				issues = append(issues, IntegrityIssue{
					Code: "invalid_json", Collection: receipt, Key: parts, Field: "targetAmount",
					Message: fmt.Sprintf("%s %s targetAmount out of range [0, %d]", receipt, formatRecordKey(parts), c10MaxGoalUSDCents),
				})
			} else {
				targetCents = cents
				targetKnown = true
			}
		}
	}

	basis := "nominal"
	if rawBasis, ok := rawFields["targetAmountBasis"]; ok && !nullField["targetAmountBasis"] {
		if err := json.Unmarshal(rawBasis, &basis); err != nil || (basis != "nominal" && basis != "real_today") {
			issues = append(issues, IntegrityIssue{
				Code: "invalid_json", Collection: receipt, Key: parts, Field: "targetAmountBasis",
				Message: fmt.Sprintf("%s %s has invalid targetAmountBasis", receipt, formatRecordKey(parts)),
			})
			basis = ""
		}
	}
	rawInfRef, hasInfRef := rawFields["inflationReferenceDate"]
	switch basis {
	case "real_today":
		if !hasInfRef {
			issues = append(issues, IntegrityIssue{
				Code: "invalid_json", Collection: receipt, Key: parts, Field: "inflationReferenceDate",
				Message: fmt.Sprintf("%s %s inflationReferenceDate is required when targetAmountBasis is real_today", receipt, formatRecordKey(parts)),
			})
		} else if !nullField["inflationReferenceDate"] {
			if _, iss := validateC7CivilDate(receipt, parts, "inflationReferenceDate", rawInfRef); iss != nil {
				issues = append(issues, *iss)
			}
		}
	case "nominal":
		if hasInfRef && !nullField["inflationReferenceDate"] {
			issues = append(issues, IntegrityIssue{
				Code: "invalid_json", Collection: receipt, Key: parts, Field: "inflationReferenceDate",
				Message: fmt.Sprintf("%s %s inflationReferenceDate is only permitted when targetAmountBasis is real_today", receipt, formatRecordKey(parts)),
			})
		}
	}

	var targetDate string
	if rawTD, ok := rawFields["targetDate"]; ok && !nullField["targetDate"] {
		if d, iss := validateC7CivilDate(receipt, parts, "targetDate", rawTD); iss != nil {
			issues = append(issues, *iss)
		} else {
			targetDate = d
		}
	}

	if rawRange, ok := rawFields["targetDateRange"]; ok && !nullField["targetDateRange"] {
		var rf map[string]json.RawMessage
		if err := json.Unmarshal(rawRange, &rf); err != nil || rf == nil {
			issues = append(issues, IntegrityIssue{
				Code: "invalid_json", Collection: receipt, Key: parts, Field: "targetDateRange",
				Message: fmt.Sprintf("%s %s targetDateRange must be an object", receipt, formatRecordKey(parts)),
			})
		} else {
			rNull, rIssues := checkC6ObjectFields(receipt, parts, "targetDateRange", rf, c10GoalDateRangeAllowedFields)
			issues = append(issues, rIssues...)
			var earliest, latest string
			if rawE, ok := rf["earliest"]; !ok {
				issues = append(issues, IntegrityIssue{
					Code: "invalid_json", Collection: receipt, Key: parts, Field: "targetDateRange.earliest",
					Message: fmt.Sprintf("%s %s targetDateRange missing earliest", receipt, formatRecordKey(parts)),
				})
			} else if !rNull["earliest"] {
				if d, iss := validateC7CivilDate(receipt, parts, "targetDateRange.earliest", rawE); iss != nil {
					issues = append(issues, *iss)
				} else {
					earliest = d
				}
			}
			if rawL, ok := rf["latest"]; !ok {
				issues = append(issues, IntegrityIssue{
					Code: "invalid_json", Collection: receipt, Key: parts, Field: "targetDateRange.latest",
					Message: fmt.Sprintf("%s %s targetDateRange missing latest", receipt, formatRecordKey(parts)),
				})
			} else if !rNull["latest"] {
				if d, iss := validateC7CivilDate(receipt, parts, "targetDateRange.latest", rawL); iss != nil {
					issues = append(issues, *iss)
				} else {
					latest = d
				}
			}
			if earliest != "" && latest != "" {
				if earliest > latest {
					issues = append(issues, IntegrityIssue{
						Code: "invalid_json", Collection: receipt, Key: parts, Field: "targetDateRange.latest",
						Message: fmt.Sprintf("%s %s targetDateRange.latest %s precedes earliest %s", receipt, formatRecordKey(parts), latest, earliest),
					})
				} else if targetDate != "" && (targetDate < earliest || targetDate > latest) {
					issues = append(issues, IntegrityIssue{
						Code: "invalid_json", Collection: receipt, Key: parts, Field: "targetDate",
						Message: fmt.Sprintf("%s %s targetDate %s outside targetDateRange [%s, %s]", receipt, formatRecordKey(parts), targetDate, earliest, latest),
					})
				}
			}
		}
	}

	if rawFlex, ok := rawFields["flexibility"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code: "invalid_json", Collection: receipt, Key: parts, Field: "flexibility",
			Message: fmt.Sprintf("%s %s missing required field flexibility", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["flexibility"] {
		issues = append(issues, validateC10GoalFlexibility(receipt, parts, rawFlex, targetKnown, targetCents)...)
	}

	if rawOwners, ok := rawFields["ownerEntityIds"]; ok && !nullField["ownerEntityIds"] {
		issues = append(issues, validateC10UniqueStringSlice(receipt, parts, "ownerEntityIds", rawOwners, isStoredInventoryLabel, "")...)
	}
	if rawBens, ok := rawFields["beneficiaryEntityIds"]; ok && !nullField["beneficiaryEntityIds"] {
		issues = append(issues, validateC10UniqueStringSlice(receipt, parts, "beneficiaryEntityIds", rawBens, isStoredInventoryLabel, "")...)
	}
	if rawSources, ok := rawFields["fundingSources"]; ok && !nullField["fundingSources"] {
		issues = append(issues, validateC10GoalFundingSources(receipt, parts, rawSources)...)
	}
	if rawManual, ok := rawFields["manualProgressOverride"]; ok && !nullField["manualProgressOverride"] {
		var mf map[string]json.RawMessage
		if err := json.Unmarshal(rawManual, &mf); err != nil || mf == nil {
			issues = append(issues, IntegrityIssue{
				Code: "invalid_json", Collection: receipt, Key: parts, Field: "manualProgressOverride",
				Message: fmt.Sprintf("%s %s manualProgressOverride must be an object", receipt, formatRecordKey(parts)),
			})
		} else {
			mNull, mIssues := checkC6ObjectFields(receipt, parts, "manualProgressOverride", mf, c10GoalManualProgressAllowedFields)
			issues = append(issues, mIssues...)
			if rawAmt, ok := mf["amount"]; !ok {
				issues = append(issues, IntegrityIssue{
					Code: "invalid_json", Collection: receipt, Key: parts, Field: "manualProgressOverride.amount",
					Message: fmt.Sprintf("%s %s manualProgressOverride missing amount", receipt, formatRecordKey(parts)),
				})
			} else if !mNull["amount"] {
				cents, known, err := parseStoredBalance(rawAmt)
				if err != nil || (known && (cents < 0 || cents > c10MaxGoalUSDCents)) {
					issues = append(issues, IntegrityIssue{
						Code: "invalid_json", Collection: receipt, Key: parts, Field: "manualProgressOverride.amount",
						Message: fmt.Sprintf("%s %s invalid manualProgressOverride.amount", receipt, formatRecordKey(parts)),
					})
				}
			}
			if rawAsOf, ok := mf["asOf"]; !ok {
				issues = append(issues, IntegrityIssue{
					Code: "invalid_json", Collection: receipt, Key: parts, Field: "manualProgressOverride.asOf",
					Message: fmt.Sprintf("%s %s manualProgressOverride missing asOf", receipt, formatRecordKey(parts)),
				})
			} else if !mNull["asOf"] {
				if _, iss := validateC7CivilDate(receipt, parts, "manualProgressOverride.asOf", rawAsOf); iss != nil {
					issues = append(issues, *iss)
				}
			}
		}
	}
	if rawDeps, ok := rawFields["dependsOnGoalIds"]; ok && !nullField["dependsOnGoalIds"] {
		issues = append(issues, validateC10UniqueStringSlice(receipt, parts, "dependsOnGoalIds", rawDeps, isValidC6RecordID, id)...)
	}
	for _, linkField := range []string{"linkedScenarioId", "linkedSinkingFundBillId"} {
		if rawLink, ok := rawFields[linkField]; ok && !nullField[linkField] {
			var s string
			if err := json.Unmarshal(rawLink, &s); err != nil || !isStoredInventoryLabel(s) || len(s) > c10MaxLinkIDBytes {
				issues = append(issues, IntegrityIssue{
					Code: "invalid_json", Collection: receipt, Key: parts, Field: linkField,
					Message: fmt.Sprintf("%s %s has invalid %s", receipt, formatRecordKey(parts), linkField),
				})
			}
		}
	}
	issues = append(issues, validateC10Notes(receipt, parts, rawFields, nullField)...)

	return issues
}

func validateC10GoalRecurrence(receipt string, parts []string, raw json.RawMessage) []IntegrityIssue {
	var rf map[string]json.RawMessage
	if err := json.Unmarshal(raw, &rf); err != nil || rf == nil {
		return []IntegrityIssue{{
			Code: "invalid_json", Collection: receipt, Key: parts, Field: "recurrence",
			Message: fmt.Sprintf("%s %s recurrence must be an object", receipt, formatRecordKey(parts)),
		}}
	}
	rNull, issues := checkC6ObjectFields(receipt, parts, "recurrence", rf, c10GoalRecurrenceAllowedFields)
	if rawFreq, ok := rf["frequency"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code: "invalid_json", Collection: receipt, Key: parts, Field: "recurrence.frequency",
			Message: fmt.Sprintf("%s %s recurrence missing frequency", receipt, formatRecordKey(parts)),
		})
	} else if !rNull["frequency"] {
		var freq string
		if err := json.Unmarshal(rawFreq, &freq); err != nil || (freq != "monthly" && freq != "quarterly" && freq != "annual") {
			issues = append(issues, IntegrityIssue{
				Code: "invalid_json", Collection: receipt, Key: parts, Field: "recurrence.frequency",
				Message: fmt.Sprintf("%s %s recurrence has invalid frequency", receipt, formatRecordKey(parts)),
			})
		}
	}
	if rawCount, ok := rf["occurrenceCount"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code: "invalid_json", Collection: receipt, Key: parts, Field: "recurrence.occurrenceCount",
			Message: fmt.Sprintf("%s %s recurrence missing occurrenceCount", receipt, formatRecordKey(parts)),
		})
	} else if !rNull["occurrenceCount"] {
		if _, iss := validateC10BoundedInt(receipt, parts, "recurrence.occurrenceCount", rawCount, 1, c10MaxOccurrenceCount); iss != nil {
			issues = append(issues, *iss)
		}
	}
	if rawInf, ok := rf["annualInflationBps"]; ok && !rNull["annualInflationBps"] {
		if _, iss := validateC10BoundedInt(receipt, parts, "recurrence.annualInflationBps", rawInf, c10MinInflationBps, c10MaxInflationBps); iss != nil {
			issues = append(issues, *iss)
		}
	}
	return issues
}

func validateC10GoalFlexibility(receipt string, parts []string, raw json.RawMessage, targetKnown bool, targetCents int64) []IntegrityIssue {
	var ff map[string]json.RawMessage
	if err := json.Unmarshal(raw, &ff); err != nil || ff == nil {
		return []IntegrityIssue{{
			Code: "invalid_json", Collection: receipt, Key: parts, Field: "flexibility",
			Message: fmt.Sprintf("%s %s flexibility must be an object", receipt, formatRecordKey(parts)),
		}}
	}
	fNull, issues := checkC6ObjectFields(receipt, parts, "flexibility", ff, c10GoalFlexibilityAllowedFields)
	if rawAF, ok := ff["amountFlexibility"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code: "invalid_json", Collection: receipt, Key: parts, Field: "flexibility.amountFlexibility",
			Message: fmt.Sprintf("%s %s flexibility missing amountFlexibility", receipt, formatRecordKey(parts)),
		})
	} else if !fNull["amountFlexibility"] {
		var af string
		if err := json.Unmarshal(rawAF, &af); err != nil || (af != "fixed" && af != "flexible" && af != "discretionary") {
			issues = append(issues, IntegrityIssue{
				Code: "invalid_json", Collection: receipt, Key: parts, Field: "flexibility.amountFlexibility",
				Message: fmt.Sprintf("%s %s flexibility has invalid amountFlexibility", receipt, formatRecordKey(parts)),
			})
		}
	}
	if rawMin, ok := ff["minAcceptableAmount"]; ok && !fNull["minAcceptableAmount"] {
		cents, iss := validateC10NonNegUSD(receipt, parts, "flexibility.minAcceptableAmount", rawMin, c10MaxGoalUSDCents)
		if iss != nil {
			issues = append(issues, *iss)
		} else if targetKnown && cents > targetCents {
			issues = append(issues, IntegrityIssue{
				Code: "invalid_json", Collection: receipt, Key: parts, Field: "flexibility.minAcceptableAmount",
				Message: fmt.Sprintf("%s %s flexibility.minAcceptableAmount exceeds targetAmount", receipt, formatRecordKey(parts)),
			})
		}
	}
	var tf string
	if rawTF, ok := ff["timingFlexibility"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code: "invalid_json", Collection: receipt, Key: parts, Field: "flexibility.timingFlexibility",
			Message: fmt.Sprintf("%s %s flexibility missing timingFlexibility", receipt, formatRecordKey(parts)),
		})
	} else if !fNull["timingFlexibility"] {
		if err := json.Unmarshal(rawTF, &tf); err != nil || (tf != "fixed" && tf != "flexible_months" && tf != "flexible_years") {
			issues = append(issues, IntegrityIssue{
				Code: "invalid_json", Collection: receipt, Key: parts, Field: "flexibility.timingFlexibility",
				Message: fmt.Sprintf("%s %s flexibility has invalid timingFlexibility", receipt, formatRecordKey(parts)),
			})
		}
	}
	if rawDelay, ok := ff["maxDelayMonths"]; ok && !fNull["maxDelayMonths"] {
		delay, iss := validateC10BoundedInt(receipt, parts, "flexibility.maxDelayMonths", rawDelay, 0, c10MaxDelayMonths)
		if iss != nil {
			issues = append(issues, *iss)
		} else if tf == "fixed" && delay != 0 {
			issues = append(issues, IntegrityIssue{
				Code: "invalid_json", Collection: receipt, Key: parts, Field: "flexibility.maxDelayMonths",
				Message: fmt.Sprintf("%s %s flexibility.maxDelayMonths must be 0 when timingFlexibility is fixed", receipt, formatRecordKey(parts)),
			})
		}
	}
	return issues
}

func validateC10GoalFundingSources(receipt string, parts []string, raw json.RawMessage) []IntegrityIssue {
	var rawItems []json.RawMessage
	if err := json.Unmarshal(raw, &rawItems); err != nil {
		return []IntegrityIssue{{
			Code: "invalid_json", Collection: receipt, Key: parts, Field: "fundingSources",
			Message: fmt.Sprintf("%s %s fundingSources must be an array", receipt, formatRecordKey(parts)),
		}}
	}
	var issues []IntegrityIssue
	if len(rawItems) > c10MaxFundingSources {
		issues = append(issues, IntegrityIssue{
			Code: "invalid_json", Collection: receipt, Key: parts, Field: "fundingSources",
			Message: fmt.Sprintf("%s %s fundingSources exceeds maximum %d entries", receipt, formatRecordKey(parts), c10MaxFundingSources),
		})
	}
	type sourceKey struct{ kind, ref string }
	seen := make(map[sourceKey]struct{}, len(rawItems))
	for i, itemRaw := range rawItems {
		prefix := fmt.Sprintf("fundingSources[%d]", i)
		if bytes.Equal(bytes.TrimSpace(itemRaw), []byte("null")) {
			issues = append(issues, IntegrityIssue{
				Code: "invalid_json", Collection: receipt, Key: parts, Field: prefix,
				Message: fmt.Sprintf("%s %s %s must not be null", receipt, formatRecordKey(parts), prefix),
			})
			continue
		}
		var sf map[string]json.RawMessage
		if err := json.Unmarshal(itemRaw, &sf); err != nil || sf == nil {
			issues = append(issues, IntegrityIssue{
				Code: "invalid_json", Collection: receipt, Key: parts, Field: prefix,
				Message: fmt.Sprintf("%s %s %s must be an object", receipt, formatRecordKey(parts), prefix),
			})
			continue
		}
		sNull, sIssues := checkC6ObjectFields(receipt, parts, prefix, sf, c10GoalFundingSourceAllowedFields)
		issues = append(issues, sIssues...)

		var kind string
		kindOK := false
		if rawKind, ok := sf["sourceKind"]; !ok {
			issues = append(issues, IntegrityIssue{
				Code: "invalid_json", Collection: receipt, Key: parts, Field: prefix + ".sourceKind",
				Message: fmt.Sprintf("%s %s %s missing sourceKind", receipt, formatRecordKey(parts), prefix),
			})
		} else if !sNull["sourceKind"] {
			if err := json.Unmarshal(rawKind, &kind); err != nil || !isValidC10GoalFundingSourceKind(kind) {
				issues = append(issues, IntegrityIssue{
					Code: "invalid_json", Collection: receipt, Key: parts, Field: prefix + ".sourceKind",
					Message: fmt.Sprintf("%s %s %s has invalid sourceKind", receipt, formatRecordKey(parts), prefix),
				})
			} else {
				kindOK = true
			}
		}

		var ref string
		refOK := false
		if rawRef, ok := sf["sourceRef"]; !ok {
			issues = append(issues, IntegrityIssue{
				Code: "invalid_json", Collection: receipt, Key: parts, Field: prefix + ".sourceRef",
				Message: fmt.Sprintf("%s %s %s missing sourceRef", receipt, formatRecordKey(parts), prefix),
			})
		} else if !sNull["sourceRef"] {
			if err := json.Unmarshal(rawRef, &ref); err != nil || (kindOK && !isValidC10SourceRef(kind, ref)) || (!kindOK && ref == "") {
				issues = append(issues, IntegrityIssue{
					Code: "invalid_json", Collection: receipt, Key: parts, Field: prefix + ".sourceRef",
					Message: fmt.Sprintf("%s %s %s has invalid sourceRef", receipt, formatRecordKey(parts), prefix),
				})
			} else {
				refOK = true
			}
		}

		if kindOK && refOK {
			key := sourceKey{kind: kind, ref: ref}
			if _, dup := seen[key]; dup {
				issues = append(issues, IntegrityIssue{
					Code: "invalid_json", Collection: receipt, Key: parts, Field: prefix + ".sourceRef",
					Message: fmt.Sprintf("%s %s duplicate funding source (%s, %s)", receipt, formatRecordKey(parts), kind, ref),
				})
			} else {
				seen[key] = struct{}{}
			}
		}

		if rawAlloc, ok := sf["allocationBps"]; ok && !sNull["allocationBps"] {
			if _, iss := validateC10BoundedInt(receipt, parts, prefix+".allocationBps", rawAlloc, c10MinAllocationBps, c10MaxAllocationBps); iss != nil {
				issues = append(issues, *iss)
			}
		}
		if rawPlanned, ok := sf["plannedMonthlyContribution"]; ok && !sNull["plannedMonthlyContribution"] {
			if _, iss := validateC10NonNegUSD(receipt, parts, prefix+".plannedMonthlyContribution", rawPlanned, c10MaxGoalUSDCents); iss != nil {
				issues = append(issues, *iss)
			}
		}
		if rawRet, ok := sf["expectedAnnualReturnBps"]; ok && !sNull["expectedAnnualReturnBps"] {
			if _, iss := validateC10BoundedInt(receipt, parts, prefix+".expectedAnnualReturnBps", rawRet, c10MinReturnBps, c10MaxReturnBps); iss != nil {
				issues = append(issues, *iss)
			}
		}

		rawOverride, hasOverride := sf["overrideBalance"]
		if kindOK {
			switch {
			case kind == "dedicated_cash_override" && !hasOverride:
				issues = append(issues, IntegrityIssue{
					Code: "invalid_json", Collection: receipt, Key: parts, Field: prefix + ".overrideBalance",
					Message: fmt.Sprintf("%s %s %s overrideBalance is required when sourceKind is dedicated_cash_override", receipt, formatRecordKey(parts), prefix),
				})
			case kind != "dedicated_cash_override" && hasOverride && !sNull["overrideBalance"]:
				issues = append(issues, IntegrityIssue{
					Code: "invalid_json", Collection: receipt, Key: parts, Field: prefix + ".overrideBalance",
					Message: fmt.Sprintf("%s %s %s overrideBalance is only permitted when sourceKind is dedicated_cash_override", receipt, formatRecordKey(parts), prefix),
				})
			case hasOverride && !sNull["overrideBalance"]:
				if _, iss := validateC10NonNegUSD(receipt, parts, prefix+".overrideBalance", rawOverride, c10MaxGoalUSDCents); iss != nil {
					issues = append(issues, *iss)
				}
			}
		}
	}
	return issues
}

func validateHouseholdLifeEventPayload(receipt string, parts []string, rawPayload []byte) []IntegrityIssue {
	var rawFields map[string]json.RawMessage
	if err := json.Unmarshal(rawPayload, &rawFields); err != nil || rawFields == nil {
		return []IntegrityIssue{{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "payload",
			Message:    fmt.Sprintf("%s %s payload must be a JSON object", receipt, formatRecordKey(parts)),
		}}
	}
	nullField, issues := checkC6ObjectFields(receipt, parts, "", rawFields, c10LifeEventAllowedFields)

	_, idIssues := validateC10IDAndKey(receipt, parts, rawFields, nullField)
	issues = append(issues, idIssues...)
	issues = append(issues, validateC10Name(receipt, parts, rawFields, nullField)...)

	if rawKind, ok := rawFields["kind"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code: "invalid_json", Collection: receipt, Key: parts, Field: "kind",
			Message: fmt.Sprintf("%s %s missing required field kind", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["kind"] {
		var kind string
		if err := json.Unmarshal(rawKind, &kind); err != nil || !isValidC10LifeEventKind(kind) {
			issues = append(issues, IntegrityIssue{
				Code: "invalid_json", Collection: receipt, Key: parts, Field: "kind",
				Message: fmt.Sprintf("%s %s has invalid kind", receipt, formatRecordKey(parts)),
			})
		}
	}

	if rawStatus, ok := rawFields["status"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code: "invalid_json", Collection: receipt, Key: parts, Field: "status",
			Message: fmt.Sprintf("%s %s missing required field status", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["status"] {
		var status string
		if err := json.Unmarshal(rawStatus, &status); err != nil || !isValidC10LifeEventStatus(status) {
			issues = append(issues, IntegrityIssue{
				Code: "invalid_json", Collection: receipt, Key: parts, Field: "status",
				Message: fmt.Sprintf("%s %s has invalid status", receipt, formatRecordKey(parts)),
			})
		}
	}

	var eventDate string
	if rawED, ok := rawFields["eventDate"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code: "invalid_json", Collection: receipt, Key: parts, Field: "eventDate",
			Message: fmt.Sprintf("%s %s missing required field eventDate", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["eventDate"] {
		if d, iss := validateC7CivilDate(receipt, parts, "eventDate", rawED); iss != nil {
			issues = append(issues, *iss)
		} else {
			eventDate = d
		}
	}

	if rawEnd, ok := rawFields["endDate"]; ok && !nullField["endDate"] {
		if d, iss := validateC7CivilDate(receipt, parts, "endDate", rawEnd); iss != nil {
			issues = append(issues, *iss)
		} else if eventDate != "" && d < eventDate {
			issues = append(issues, IntegrityIssue{
				Code: "invalid_json", Collection: receipt, Key: parts, Field: "endDate",
				Message: fmt.Sprintf("%s %s endDate %s precedes eventDate %s", receipt, formatRecordKey(parts), d, eventDate),
			})
		}
	}

	if rawEnts, ok := rawFields["affectedEntityIds"]; ok && !nullField["affectedEntityIds"] {
		issues = append(issues, validateC10UniqueStringSlice(receipt, parts, "affectedEntityIds", rawEnts, isStoredInventoryLabel, "")...)
	}
	if rawGoals, ok := rawFields["affectedGoalIds"]; ok && !nullField["affectedGoalIds"] {
		issues = append(issues, validateC10UniqueStringSlice(receipt, parts, "affectedGoalIds", rawGoals, isValidC6RecordID, "")...)
	}

	if rawImpacts, ok := rawFields["impacts"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code: "invalid_json", Collection: receipt, Key: parts, Field: "impacts",
			Message: fmt.Sprintf("%s %s missing required field impacts", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["impacts"] {
		issues = append(issues, validateC10LifeEventImpacts(receipt, parts, rawImpacts)...)
	}

	if rawMap, ok := rawFields["investMapping"]; ok && !nullField["investMapping"] {
		issues = append(issues, validateC10LifeEventInvestMapping(receipt, parts, rawMap)...)
	}
	issues = append(issues, validateC10Notes(receipt, parts, rawFields, nullField)...)

	return issues
}

func validateC10LifeEventImpacts(receipt string, parts []string, raw json.RawMessage) []IntegrityIssue {
	var im map[string]json.RawMessage
	if err := json.Unmarshal(raw, &im); err != nil || im == nil {
		return []IntegrityIssue{{
			Code: "invalid_json", Collection: receipt, Key: parts, Field: "impacts",
			Message: fmt.Sprintf("%s %s impacts must be an object", receipt, formatRecordKey(parts)),
		}}
	}
	iNull, issues := checkC6ObjectFields(receipt, parts, "impacts", im, c10LifeEventImpactsAllowedFields)
	if rawTT, ok := im["taxTreatment"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code: "invalid_json", Collection: receipt, Key: parts, Field: "impacts.taxTreatment",
			Message: fmt.Sprintf("%s %s impacts missing required field taxTreatment", receipt, formatRecordKey(parts)),
		})
	} else if !iNull["taxTreatment"] {
		var tt string
		if err := json.Unmarshal(rawTT, &tt); err != nil || !isValidC10TaxTreatment(tt) {
			issues = append(issues, IntegrityIssue{
				Code: "invalid_json", Collection: receipt, Key: parts, Field: "impacts.taxTreatment",
				Message: fmt.Sprintf("%s %s impacts has invalid taxTreatment", receipt, formatRecordKey(parts)),
			})
		}
	}
	for _, balField := range []string{
		"monthlyIncomeDelta", "monthlyExpenseDelta", "oneTimeCashFlow", "oneTimeTaxImpact",
		"assetValuationDelta", "liabilityPrincipalDelta", "liabilityMonthlyPaymentDelta",
	} {
		if rawBal, ok := im[balField]; ok && !iNull[balField] {
			if _, _, err := parseStoredBalance(rawBal); err != nil {
				issues = append(issues, IntegrityIssue{
					Code: "invalid_json", Collection: receipt, Key: parts, Field: "impacts." + balField,
					Message: fmt.Sprintf("%s %s invalid impacts.%s: %v", receipt, formatRecordKey(parts), balField, err),
				})
			}
		}
	}
	if rawFS, ok := im["taxFilingStatusAfter"]; ok && !iNull["taxFilingStatusAfter"] {
		var fs string
		if err := json.Unmarshal(rawFS, &fs); err != nil || !isValidC10FilingStatus(fs) {
			issues = append(issues, IntegrityIssue{
				Code: "invalid_json", Collection: receipt, Key: parts, Field: "impacts.taxFilingStatusAfter",
				Message: fmt.Sprintf("%s %s impacts has invalid taxFilingStatusAfter", receipt, formatRecordKey(parts)),
			})
		}
	}
	return issues
}

func validateC10LifeEventInvestMapping(receipt string, parts []string, raw json.RawMessage) []IntegrityIssue {
	var mm map[string]json.RawMessage
	if err := json.Unmarshal(raw, &mm); err != nil || mm == nil {
		return []IntegrityIssue{{
			Code: "invalid_json", Collection: receipt, Key: parts, Field: "investMapping",
			Message: fmt.Sprintf("%s %s investMapping must be an object", receipt, formatRecordKey(parts)),
		}}
	}
	mNull, issues := checkC6ObjectFields(receipt, parts, "investMapping", mm, c10LifeEventInvestMappingAllowedFields)
	if rawEI, ok := mm["earnerIndex"]; ok && !mNull["earnerIndex"] {
		if _, iss := validateC10BoundedInt(receipt, parts, "investMapping.earnerIndex", rawEI, 0, 1); iss != nil {
			issues = append(issues, *iss)
		}
	}
	if rawSF, ok := mm["survivorSpendingFactorBps"]; ok && !mNull["survivorSpendingFactorBps"] {
		if _, iss := validateC10BoundedInt(receipt, parts, "investMapping.survivorSpendingFactorBps", rawSF, 0, c10MaxSurvivorFactorBps); iss != nil {
			issues = append(issues, *iss)
		}
	}
	for _, usdField := range []string{"newAnnualSalary", "lifeInsuranceLumpSum", "ssSurvivorAnnualBenefit", "ltdAnnualBenefit"} {
		if rawUSD, ok := mm[usdField]; ok && !mNull[usdField] {
			if _, iss := validateC10NonNegUSD(receipt, parts, "investMapping."+usdField, rawUSD, 0); iss != nil {
				issues = append(issues, *iss)
			}
		}
	}
	if rawTaxable, ok := mm["ltdIsTaxable"]; ok && !mNull["ltdIsTaxable"] {
		var b bool
		if err := json.Unmarshal(rawTaxable, &b); err != nil {
			issues = append(issues, IntegrityIssue{
				Code: "invalid_json", Collection: receipt, Key: parts, Field: "investMapping.ltdIsTaxable",
				Message: fmt.Sprintf("%s %s investMapping.ltdIsTaxable must be a boolean", receipt, formatRecordKey(parts)),
			})
		}
	}
	return issues
}

func validateBaselinePlanPayload(receipt string, parts []string, rawPayload []byte) []IntegrityIssue {
	var rawFields map[string]json.RawMessage
	if err := json.Unmarshal(rawPayload, &rawFields); err != nil || rawFields == nil {
		return []IntegrityIssue{{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "payload",
			Message:    fmt.Sprintf("%s %s payload must be a JSON object", receipt, formatRecordKey(parts)),
		}}
	}
	nullField, issues := checkC6ObjectFields(receipt, parts, "", rawFields, c10BaselinePlanAllowedFields)

	_, idIssues := validateC10IDAndKey(receipt, parts, rawFields, nullField)
	issues = append(issues, idIssues...)
	issues = append(issues, validateC10Name(receipt, parts, rawFields, nullField)...)

	if rawStatus, ok := rawFields["status"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code: "invalid_json", Collection: receipt, Key: parts, Field: "status",
			Message: fmt.Sprintf("%s %s missing required field status", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["status"] {
		var status string
		if err := json.Unmarshal(rawStatus, &status); err != nil || (status != "active" && status != "archived") {
			issues = append(issues, IntegrityIssue{
				Code: "invalid_json", Collection: receipt, Key: parts, Field: "status",
				Message: fmt.Sprintf("%s %s has invalid status", receipt, formatRecordKey(parts)),
			})
		}
	}

	if rawBindings, ok := rawFields["bindings"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code: "invalid_json", Collection: receipt, Key: parts, Field: "bindings",
			Message: fmt.Sprintf("%s %s missing required field bindings", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["bindings"] {
		issues = append(issues, validateC10BaselineBindings(receipt, parts, rawBindings)...)
	}

	if rawAssump, ok := rawFields["assumptions"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code: "invalid_json", Collection: receipt, Key: parts, Field: "assumptions",
			Message: fmt.Sprintf("%s %s missing required field assumptions", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["assumptions"] {
		issues = append(issues, validateC10BaselineAssumptions(receipt, parts, rawAssump)...)
	}

	issues = append(issues, validateC10Notes(receipt, parts, rawFields, nullField)...)

	return issues
}

func validateC10BaselineBindings(receipt string, parts []string, raw json.RawMessage) []IntegrityIssue {
	var bf map[string]json.RawMessage
	if err := json.Unmarshal(raw, &bf); err != nil || bf == nil {
		return []IntegrityIssue{{
			Code: "invalid_json", Collection: receipt, Key: parts, Field: "bindings",
			Message: fmt.Sprintf("%s %s bindings must be an object", receipt, formatRecordKey(parts)),
		}}
	}
	bNull, issues := checkC6ObjectFields(receipt, parts, "bindings", bf, c10BaselineBindingsAllowedFields)

	if rawScen, ok := bf["scenarioId"]; ok && !bNull["scenarioId"] {
		var s string
		if err := json.Unmarshal(rawScen, &s); err != nil || (s != "" && (!isStoredInventoryLabel(s) || len(s) > c10MaxLinkIDBytes)) {
			issues = append(issues, IntegrityIssue{
				Code: "invalid_json", Collection: receipt, Key: parts, Field: "bindings.scenarioId",
				Message: fmt.Sprintf("%s %s bindings has invalid scenarioId", receipt, formatRecordKey(parts)),
			})
		}
	}

	if rawMode, ok := bf["budgetCashMode"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code: "invalid_json", Collection: receipt, Key: parts, Field: "bindings.budgetCashMode",
			Message: fmt.Sprintf("%s %s bindings missing required field budgetCashMode", receipt, formatRecordKey(parts)),
		})
	} else if !bNull["budgetCashMode"] {
		var mode string
		if err := json.Unmarshal(rawMode, &mode); err != nil || (mode != "live_budget_cash" && mode != "latest_monthly_close" && mode != "none") {
			issues = append(issues, IntegrityIssue{
				Code: "invalid_json", Collection: receipt, Key: parts, Field: "bindings.budgetCashMode",
				Message: fmt.Sprintf("%s %s bindings has invalid budgetCashMode", receipt, formatRecordKey(parts)),
			})
		}
	}

	for _, boolField := range []string{
		"bindAllActiveInvestmentAccounts",
		"bindAllActiveLoans",
		"bindAllActiveProperties",
		"bindAllActiveOtherAssets",
		"bindAllActiveGoals",
		"bindAllPlannedLifeEvents",
	} {
		if rawBool, ok := bf[boolField]; ok && !bNull[boolField] {
			var v bool
			if err := json.Unmarshal(rawBool, &v); err != nil {
				issues = append(issues, IntegrityIssue{
					Code: "invalid_json", Collection: receipt, Key: parts, Field: "bindings." + boolField,
					Message: fmt.Sprintf("%s %s bindings.%s must be a boolean", receipt, formatRecordKey(parts), boolField),
				})
			}
		}
	}

	for _, sliceField := range []string{
		"investmentAccountIds", "lenderLoanIds", "realEstatePropertyIds", "otherAssetIds",
	} {
		if rawSlice, ok := bf[sliceField]; ok && !bNull[sliceField] {
			issues = append(issues, validateC10UniqueStringSlice(receipt, parts, "bindings."+sliceField, rawSlice, isStoredInventoryLabel, "")...)
		}
	}
	for _, sliceField := range []string{"goalIds", "lifeEventIds"} {
		if rawSlice, ok := bf[sliceField]; ok && !bNull[sliceField] {
			issues = append(issues, validateC10UniqueStringSlice(receipt, parts, "bindings."+sliceField, rawSlice, isValidC6RecordID, "")...)
		}
	}

	for _, srcField := range []string{"incomeSource", "expenseSource"} {
		if rawSrc, ok := bf[srcField]; !ok {
			issues = append(issues, IntegrityIssue{
				Code: "invalid_json", Collection: receipt, Key: parts, Field: "bindings." + srcField,
				Message: fmt.Sprintf("%s %s bindings missing required field %s", receipt, formatRecordKey(parts), srcField),
			})
		} else if !bNull[srcField] {
			var src string
			if err := json.Unmarshal(rawSrc, &src); err != nil || (src != "budget_recurring" && src != "assumption_only") {
				issues = append(issues, IntegrityIssue{
					Code: "invalid_json", Collection: receipt, Key: parts, Field: "bindings." + srcField,
					Message: fmt.Sprintf("%s %s bindings has invalid %s", receipt, formatRecordKey(parts), srcField),
				})
			}
		}
	}

	return issues
}

func validateC10BaselineAssumptions(receipt string, parts []string, raw json.RawMessage) []IntegrityIssue {
	var af map[string]json.RawMessage
	if err := json.Unmarshal(raw, &af); err != nil || af == nil {
		return []IntegrityIssue{{
			Code: "invalid_json", Collection: receipt, Key: parts, Field: "assumptions",
			Message: fmt.Sprintf("%s %s assumptions must be an object", receipt, formatRecordKey(parts)),
		}}
	}
	aNull, issues := checkC6ObjectFields(receipt, parts, "assumptions", af, c10BaselineAssumptionsAllowedFields)

	if rawReviewed, ok := af["assumptionsReviewedAt"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code: "invalid_json", Collection: receipt, Key: parts, Field: "assumptions.assumptionsReviewedAt",
			Message: fmt.Sprintf("%s %s assumptions missing required field assumptionsReviewedAt", receipt, formatRecordKey(parts)),
		})
	} else if !aNull["assumptionsReviewedAt"] {
		if _, iss := validateC7CivilDate(receipt, parts, "assumptions.assumptionsReviewedAt", rawReviewed); iss != nil {
			issues = append(issues, *iss)
		}
	}

	if rawMaxA, ok := af["maxAssumptionAgeDays"]; ok && !aNull["maxAssumptionAgeDays"] {
		if _, iss := validateC10BoundedInt(receipt, parts, "assumptions.maxAssumptionAgeDays", rawMaxA, 1, c10MaxAssumptionAgeDays); iss != nil {
			issues = append(issues, *iss)
		}
	}
	if rawMaxO, ok := af["maxObservationAgeDays"]; ok && !aNull["maxObservationAgeDays"] {
		if _, iss := validateC10BoundedInt(receipt, parts, "assumptions.maxObservationAgeDays", rawMaxO, 1, c10MaxObservationAgeDays); iss != nil {
			issues = append(issues, *iss)
		}
	}

	if rawHorizon, ok := af["horizonMonths"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code: "invalid_json", Collection: receipt, Key: parts, Field: "assumptions.horizonMonths",
			Message: fmt.Sprintf("%s %s assumptions missing required field horizonMonths", receipt, formatRecordKey(parts)),
		})
	} else if !aNull["horizonMonths"] {
		if _, iss := validateC10BoundedInt(receipt, parts, "assumptions.horizonMonths", rawHorizon, 1, c10MaxHorizonMonths); iss != nil {
			issues = append(issues, *iss)
		}
	}

	if rawInf, ok := af["inflationBps"]; ok && !aNull["inflationBps"] {
		if _, iss := validateC10BoundedInt(receipt, parts, "assumptions.inflationBps", rawInf, c10MinInflationBps, c10MaxInflationBps); iss != nil {
			issues = append(issues, *iss)
		}
	}

	if rawRet, ok := af["expectedReturnsBps"]; ok && !aNull["expectedReturnsBps"] {
		var rf map[string]json.RawMessage
		if err := json.Unmarshal(rawRet, &rf); err != nil || rf == nil {
			issues = append(issues, IntegrityIssue{
				Code: "invalid_json", Collection: receipt, Key: parts, Field: "assumptions.expectedReturnsBps",
				Message: fmt.Sprintf("%s %s assumptions.expectedReturnsBps must be an object", receipt, formatRecordKey(parts)),
			})
		} else {
			rNull, rIssues := checkC6ObjectFields(receipt, parts, "assumptions.expectedReturnsBps", rf, c10BaselineReturnsAllowedFields)
			issues = append(issues, rIssues...)
			for _, sleeve := range []string{
				"cashBps", "taxableBrokerageBps", "taxDeferredBps",
				"taxFreeRothBps", "education529Bps", "realEstateAppreciationBps",
			} {
				if rawBps, ok := rf[sleeve]; ok && !rNull[sleeve] {
					if _, iss := validateC10BoundedInt(receipt, parts, "assumptions.expectedReturnsBps."+sleeve, rawBps, c10MinReturnBps, c10MaxReturnBps); iss != nil {
						issues = append(issues, *iss)
					}
				}
			}
		}
	}

	for _, usdField := range []string{"assumedMonthlyIncome", "assumedMonthlyExpenses", "assumedMonthlyDebtService"} {
		if rawUSD, ok := af[usdField]; ok && !aNull[usdField] {
			if _, iss := validateC10NonNegUSD(receipt, parts, "assumptions."+usdField, rawUSD, 0); iss != nil {
				issues = append(issues, *iss)
			}
		}
	}
	if rawCap, ok := af["assumedMonthlySavingsCapacity"]; ok && !aNull["assumedMonthlySavingsCapacity"] {
		if _, err := parseStoredSignedUSD(rawCap); err != nil {
			issues = append(issues, IntegrityIssue{
				Code: "invalid_json", Collection: receipt, Key: parts, Field: "assumptions.assumedMonthlySavingsCapacity",
				Message: fmt.Sprintf("%s %s invalid assumptions.assumedMonthlySavingsCapacity: %v", receipt, formatRecordKey(parts), err),
			})
		}
	}
	if rawTax, ok := af["effectiveTaxRateBps"]; ok && !aNull["effectiveTaxRateBps"] {
		if _, iss := validateC10BoundedInt(receipt, parts, "assumptions.effectiveTaxRateBps", rawTax, 0, c10MaxEffectiveTaxRateBps); iss != nil {
			issues = append(issues, *iss)
		}
	}
	if rawFS, ok := af["filingStatus"]; ok && !aNull["filingStatus"] {
		var fs string
		if err := json.Unmarshal(rawFS, &fs); err != nil || !isValidC10FilingStatus(fs) {
			issues = append(issues, IntegrityIssue{
				Code: "invalid_json", Collection: receipt, Key: parts, Field: "assumptions.filingStatus",
				Message: fmt.Sprintf("%s %s assumptions has invalid filingStatus", receipt, formatRecordKey(parts)),
			})
		}
	}

	return issues
}
