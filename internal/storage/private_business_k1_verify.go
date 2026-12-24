package storage

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
)

const (
	privateBusinessK1MinOwnershipBps = 1
	privateBusinessK1MaxOwnershipBps = 10000
	privateBusinessK1MaxDocumentRefs = 25
)

var (
	privateBusinessK1AllowedFields = map[string]struct{}{
		"id":              {},
		"assetId":         {},
		"taxYear":         {},
		"entityForm":      {},
		"status":          {},
		"activityType":    {},
		"ownershipPctBps": {},
		"items":           {},
		"capitalAccount":  {},
		"documentRefIds":  {},
		"notes":           {},
	}

	privateBusinessK1ItemsAllowedFields = map[string]struct{}{
		"ordinaryBusinessIncome":    {},
		"netRentalRealEstateIncome": {},
		"otherNetRentalIncome":      {},
		"guaranteedPayments":        {},
		"interestIncome":            {},
		"ordinaryDividends":         {},
		"qualifiedDividends":        {},
		"netShortTermCapitalGain":   {},
		"netLongTermCapitalGain":    {},
		"section1231Gain":           {},
		"section179Deduction":       {},
		"qbiSection199AIncome":      {},
		"distributions":             {},
		"federalTaxWithheld":        {},
		"stateTaxWithheld":          {},
		"stateCode":                 {},
	}

	privateBusinessK1CapitalAccountAllowedFields = map[string]struct{}{
		"method":                   {},
		"beginningCapital":         {},
		"contributions":            {},
		"currentYearNetIncomeLoss": {},
		"otherIncreaseDecrease":    {},
		"distributions":            {},
		"endingCapital":            {},
	}
)

func isValidPrivateBusinessK1EntityForm(s string) bool {
	switch s {
	case "partnership_1065", "s_corp_1120s", "trust_estate_1041":
		return true
	default:
		return false
	}
}

func isValidPrivateBusinessK1Status(s string) bool {
	switch s {
	case "estimated", "final", "amended":
		return true
	default:
		return false
	}
}

func isValidPrivateBusinessK1ActivityType(s string) bool {
	return s == "non_passive" || s == "passive"
}

func parsePrivateBusinessK1SignedUSD(raw json.RawMessage) (int64, error) {
	cents, err := parseStoredSignedUSD(raw)
	if err != nil {
		return 0, err
	}
	if cents < -taxYearPositionMaxAmountCents || cents > taxYearPositionMaxAmountCents {
		return 0, errors.New("USD amount must be between -$1,000,000,000.00 and $1,000,000,000.00")
	}
	return cents, nil
}

// validatePrivateBusinessK1Payload validates a stored PrivateBusinessK1/v1 payload.
// Active OtherAssetPrivateBusiness and DocumentRef existence checks are enforced at
// save time so archiving an older asset or document never invalidates historical
// K-1 provenance during VerifyReader or ImportSnapshot.
func validatePrivateBusinessK1Payload(receipt string, parts []string, rawPayload []byte) []IntegrityIssue {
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
	nullField, issues := checkC6ObjectFields(receipt, parts, "", rawFields, privateBusinessK1AllowedFields)

	// 1. id (required slug, must match parts[0]).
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
		if err := json.Unmarshal(rawID, &id); err != nil || !isValidTaxYearSlug(id) {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "id",
				Message:    fmt.Sprintf("%s %s has invalid id", receipt, formatRecordKey(parts)),
			})
		} else if len(parts) > 0 && isValidTaxYearSlug(parts[0]) && id != parts[0] {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "id",
				Message:    fmt.Sprintf("%s %s payload id %q does not match key %q", receipt, formatRecordKey(parts), id, parts[0]),
			})
		}
	}

	// 2. assetId (required OtherAsset slug).
	if rawAssetID, ok := rawFields["assetId"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "assetId",
			Message:    fmt.Sprintf("%s %s missing required field assetId", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["assetId"] {
		var assetID string
		if err := json.Unmarshal(rawAssetID, &assetID); err != nil || !isOtherAssetSlug(assetID) {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "assetId",
				Message:    fmt.Sprintf("%s %s has invalid assetId", receipt, formatRecordKey(parts)),
			})
		}
	}

	// 3. taxYear (required exact integer in [1900, 2199]).
	if rawYear, ok := rawFields["taxYear"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "taxYear",
			Message:    fmt.Sprintf("%s %s missing required field taxYear", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["taxYear"] {
		y, okInt := parseStoredExactInt(rawYear)
		if !okInt || y < taxYearPositionMinYear || y > taxYearPositionMaxYear {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "taxYear",
				Message:    fmt.Sprintf("%s %s taxYear must be an integer between %d and %d", receipt, formatRecordKey(parts), taxYearPositionMinYear, taxYearPositionMaxYear),
			})
		}
	}

	// 4. entityForm (required: partnership_1065 | s_corp_1120s | trust_estate_1041).
	entityForm := ""
	entityFormValid := false
	if rawForm, ok := rawFields["entityForm"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "entityForm",
			Message:    fmt.Sprintf("%s %s missing required field entityForm", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["entityForm"] {
		var form string
		if err := json.Unmarshal(rawForm, &form); err != nil || !isValidPrivateBusinessK1EntityForm(form) {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "entityForm",
				Message:    fmt.Sprintf("%s %s has invalid entityForm", receipt, formatRecordKey(parts)),
			})
		} else {
			entityForm = form
			entityFormValid = true
		}
	}

	// 5. status (required: estimated | final | amended).
	if rawStatus, ok := rawFields["status"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "status",
			Message:    fmt.Sprintf("%s %s missing required field status", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["status"] {
		var status string
		if err := json.Unmarshal(rawStatus, &status); err != nil || !isValidPrivateBusinessK1Status(status) {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "status",
				Message:    fmt.Sprintf("%s %s has invalid status", receipt, formatRecordKey(parts)),
			})
		}
	}

	// 6. activityType (required: non_passive | passive).
	if rawActivity, ok := rawFields["activityType"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "activityType",
			Message:    fmt.Sprintf("%s %s missing required field activityType", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["activityType"] {
		var activity string
		if err := json.Unmarshal(rawActivity, &activity); err != nil || !isValidPrivateBusinessK1ActivityType(activity) {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "activityType",
				Message:    fmt.Sprintf("%s %s has invalid activityType", receipt, formatRecordKey(parts)),
			})
		}
	}

	// 7. ownershipPctBps (optional exact integer in [1, 10000]).
	if rawBps, ok := rawFields["ownershipPctBps"]; ok && !nullField["ownershipPctBps"] {
		bps, okInt := parseStoredExactInt(rawBps)
		if !okInt || bps < privateBusinessK1MinOwnershipBps || bps > privateBusinessK1MaxOwnershipBps {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "ownershipPctBps",
				Message:    fmt.Sprintf("%s %s ownershipPctBps must be an integer between %d and %d", receipt, formatRecordKey(parts), privateBusinessK1MinOwnershipBps, privateBusinessK1MaxOwnershipBps),
			})
		}
	}

	// 8. items (required JSON object).
	var itemsDistCents int64
	itemsDistValid := false
	if rawItems, ok := rawFields["items"]; !ok {
		issues = append(issues, IntegrityIssue{
			Code:       "invalid_json",
			Collection: receipt,
			Key:        parts,
			Field:      "items",
			Message:    fmt.Sprintf("%s %s missing required field items", receipt, formatRecordKey(parts)),
		})
	} else if !nullField["items"] {
		var itemsRaw map[string]json.RawMessage
		if err := json.Unmarshal(rawItems, &itemsRaw); err != nil || itemsRaw == nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "items",
				Message:    fmt.Sprintf("%s %s items must be a JSON object", receipt, formatRecordKey(parts)),
			})
		} else {
			itemsNull, itemsIssues := checkC6ObjectFields(receipt, parts, "items", itemsRaw, privateBusinessK1ItemsAllowedFields)
			issues = append(issues, itemsIssues...)

			parseSignedItem := func(field string) (int64, bool) {
				rawVal, present := itemsRaw[field]
				if !present {
					return 0, true
				}
				if itemsNull[field] {
					return 0, false
				}
				cents, err := parsePrivateBusinessK1SignedUSD(rawVal)
				if err != nil {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      "items." + field,
						Message:    fmt.Sprintf("%s %s field items.%s invalid: %v", receipt, formatRecordKey(parts), field, err),
					})
					return 0, false
				}
				return cents, true
			}

			parseNonNegItem := func(field string) (int64, bool) {
				rawVal, present := itemsRaw[field]
				if !present {
					return 0, true
				}
				if itemsNull[field] {
					return 0, false
				}
				cents, err := parseStoredNonNegativeUSD(rawVal, taxYearPositionMaxAmountCents)
				if err != nil {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      "items." + field,
						Message:    fmt.Sprintf("%s %s field items.%s invalid: %v", receipt, formatRecordKey(parts), field, err),
					})
					return 0, false
				}
				return cents, true
			}

			// Signed USD fields ([-$1B, +$1B]).
			_, _ = parseSignedItem("ordinaryBusinessIncome")
			_, _ = parseSignedItem("netRentalRealEstateIncome")
			_, _ = parseSignedItem("otherNetRentalIncome")
			_, _ = parseSignedItem("netShortTermCapitalGain")
			_, _ = parseSignedItem("netLongTermCapitalGain")
			sec1231Cents, sec1231Valid := parseSignedItem("section1231Gain")
			_, _ = parseSignedItem("qbiSection199AIncome")

			// Nonnegative USD fields ([$0.00, $1B]).
			gpCents, gpValid := parseNonNegItem("guaranteedPayments")
			_, _ = parseNonNegItem("interestIncome")
			ordDivCents, ordDivValid := parseNonNegItem("ordinaryDividends")
			qualDivCents, qualDivValid := parseNonNegItem("qualifiedDividends")
			sec179Cents, sec179Valid := parseNonNegItem("section179Deduction")
			itemsDistCents, itemsDistValid = parseNonNegItem("distributions")
			_, _ = parseNonNegItem("federalTaxWithheld")
			stateWithheldCents, stateWithheldValid := parseNonNegItem("stateTaxWithheld")

			// Cross-field statutory rules on items.
			// IRC §707(c): guaranteedPayments > 0 allowed only for partnership_1065.
			if gpValid && gpCents > 0 && entityFormValid && entityForm != "partnership_1065" {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      "items.guaranteedPayments",
					Message:    fmt.Sprintf("%s %s items.guaranteedPayments is only allowed for partnership_1065", receipt, formatRecordKey(parts)),
				})
			}

			// Form 1041: section1231Gain != 0 and section179Deduction > 0 rejected on trust_estate_1041.
			if sec1231Valid && sec1231Cents != 0 && entityFormValid && entityForm == "trust_estate_1041" {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      "items.section1231Gain",
					Message:    fmt.Sprintf("%s %s items.section1231Gain is not allowed for trust_estate_1041", receipt, formatRecordKey(parts)),
				})
			}
			if sec179Valid && sec179Cents > 0 && entityFormValid && entityForm == "trust_estate_1041" {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      "items.section179Deduction",
					Message:    fmt.Sprintf("%s %s items.section179Deduction is not allowed for trust_estate_1041", receipt, formatRecordKey(parts)),
				})
			}

			// IRC §1(h)(11): qualifiedDividends <= ordinaryDividends.
			if ordDivValid && qualDivValid && qualDivCents > ordDivCents {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      "items.qualifiedDividends",
					Message:    fmt.Sprintf("%s %s items.qualifiedDividends exceeds items.ordinaryDividends", receipt, formatRecordKey(parts)),
				})
			}

			// State withholding: stateCode required when stateTaxWithheld > 0; when present must be valid US state/DC code.
			if rawStateCode, hasStateCode := itemsRaw["stateCode"]; hasStateCode {
				if !itemsNull["stateCode"] {
					var stateCode string
					if err := json.Unmarshal(rawStateCode, &stateCode); err != nil || !isValidTaxYearUSStateCode(stateCode) {
						issues = append(issues, IntegrityIssue{
							Code:       "invalid_json",
							Collection: receipt,
							Key:        parts,
							Field:      "items.stateCode",
							Message:    fmt.Sprintf("%s %s has invalid items.stateCode", receipt, formatRecordKey(parts)),
						})
					}
				}
			} else if stateWithheldValid && stateWithheldCents > 0 {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      "items.stateCode",
					Message:    fmt.Sprintf("%s %s items.stateCode is required when items.stateTaxWithheld > 0", receipt, formatRecordKey(parts)),
				})
			}
		}
	}

	// 9. capitalAccount (optional JSON object; disallowed on trust_estate_1041).
	if rawCap, ok := rawFields["capitalAccount"]; ok && !nullField["capitalAccount"] {
		if entityFormValid && entityForm == "trust_estate_1041" {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "capitalAccount",
				Message:    fmt.Sprintf("%s %s capitalAccount is not allowed for trust_estate_1041", receipt, formatRecordKey(parts)),
			})
		} else {
			var capRaw map[string]json.RawMessage
			if err := json.Unmarshal(rawCap, &capRaw); err != nil || capRaw == nil {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      "capitalAccount",
					Message:    fmt.Sprintf("%s %s capitalAccount must be a JSON object", receipt, formatRecordKey(parts)),
				})
			} else {
				capNull, capIssues := checkC6ObjectFields(receipt, parts, "capitalAccount", capRaw, privateBusinessK1CapitalAccountAllowedFields)
				issues = append(issues, capIssues...)

				// method (required: "tax_basis" for partnership_1065, "scorp_stock_basis" for s_corp_1120s).
				if rawMethod, hasMethod := capRaw["method"]; !hasMethod {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      "capitalAccount.method",
						Message:    fmt.Sprintf("%s %s missing required field capitalAccount.method", receipt, formatRecordKey(parts)),
					})
				} else if !capNull["method"] {
					var method string
					if err := json.Unmarshal(rawMethod, &method); err != nil || (method != "tax_basis" && method != "scorp_stock_basis") {
						issues = append(issues, IntegrityIssue{
							Code:       "invalid_json",
							Collection: receipt,
							Key:        parts,
							Field:      "capitalAccount.method",
							Message:    fmt.Sprintf("%s %s has invalid capitalAccount.method", receipt, formatRecordKey(parts)),
						})
					} else if entityFormValid {
						if (entityForm == "partnership_1065" && method != "tax_basis") ||
							(entityForm == "s_corp_1120s" && method != "scorp_stock_basis") {
							issues = append(issues, IntegrityIssue{
								Code:       "invalid_json",
								Collection: receipt,
								Key:        parts,
								Field:      "capitalAccount.method",
								Message:    fmt.Sprintf("%s %s capitalAccount.method %q is incompatible with entityForm %q", receipt, formatRecordKey(parts), method, entityForm),
							})
						}
					}
				}

				isSCorp := entityFormValid && entityForm == "s_corp_1120s"

				// beginningCapital (required; nonnegative for s_corp_1120s, signed for partnership_1065).
				var begCents int64
				begValid := false
				if rawBeg, hasBeg := capRaw["beginningCapital"]; !hasBeg {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      "capitalAccount.beginningCapital",
						Message:    fmt.Sprintf("%s %s missing required field capitalAccount.beginningCapital", receipt, formatRecordKey(parts)),
					})
				} else if !capNull["beginningCapital"] {
					var err error
					if isSCorp {
						begCents, err = parseStoredNonNegativeUSD(rawBeg, taxYearPositionMaxAmountCents)
					} else {
						begCents, err = parsePrivateBusinessK1SignedUSD(rawBeg)
					}
					if err != nil {
						issues = append(issues, IntegrityIssue{
							Code:       "invalid_json",
							Collection: receipt,
							Key:        parts,
							Field:      "capitalAccount.beginningCapital",
							Message:    fmt.Sprintf("%s %s field capitalAccount.beginningCapital invalid: %v", receipt, formatRecordKey(parts), err),
						})
					} else {
						begValid = true
					}
				}

				// contributions (required; nonnegative [0, $1B]).
				var contribCents int64
				contribValid := false
				if rawContrib, hasContrib := capRaw["contributions"]; !hasContrib {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      "capitalAccount.contributions",
						Message:    fmt.Sprintf("%s %s missing required field capitalAccount.contributions", receipt, formatRecordKey(parts)),
					})
				} else if !capNull["contributions"] {
					c, err := parseStoredNonNegativeUSD(rawContrib, taxYearPositionMaxAmountCents)
					if err != nil {
						issues = append(issues, IntegrityIssue{
							Code:       "invalid_json",
							Collection: receipt,
							Key:        parts,
							Field:      "capitalAccount.contributions",
							Message:    fmt.Sprintf("%s %s field capitalAccount.contributions invalid: %v", receipt, formatRecordKey(parts), err),
						})
					} else {
						contribCents = c
						contribValid = true
					}
				}

				// currentYearNetIncomeLoss (required; signed [-$1B, +$1B]).
				var netIncCents int64
				netIncValid := false
				if rawNetInc, hasNetInc := capRaw["currentYearNetIncomeLoss"]; !hasNetInc {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      "capitalAccount.currentYearNetIncomeLoss",
						Message:    fmt.Sprintf("%s %s missing required field capitalAccount.currentYearNetIncomeLoss", receipt, formatRecordKey(parts)),
					})
				} else if !capNull["currentYearNetIncomeLoss"] {
					c, err := parsePrivateBusinessK1SignedUSD(rawNetInc)
					if err != nil {
						issues = append(issues, IntegrityIssue{
							Code:       "invalid_json",
							Collection: receipt,
							Key:        parts,
							Field:      "capitalAccount.currentYearNetIncomeLoss",
							Message:    fmt.Sprintf("%s %s field capitalAccount.currentYearNetIncomeLoss invalid: %v", receipt, formatRecordKey(parts), err),
						})
					} else {
						netIncCents = c
						netIncValid = true
					}
				}

				// otherIncreaseDecrease (optional, defaults 0; signed [-$1B, +$1B]).
				var otherIncCents int64
				otherIncValid := true
				if rawOther, hasOther := capRaw["otherIncreaseDecrease"]; hasOther {
					if capNull["otherIncreaseDecrease"] {
						otherIncValid = false
					} else {
						c, err := parsePrivateBusinessK1SignedUSD(rawOther)
						if err != nil {
							otherIncValid = false
							issues = append(issues, IntegrityIssue{
								Code:       "invalid_json",
								Collection: receipt,
								Key:        parts,
								Field:      "capitalAccount.otherIncreaseDecrease",
								Message:    fmt.Sprintf("%s %s field capitalAccount.otherIncreaseDecrease invalid: %v", receipt, formatRecordKey(parts), err),
							})
						} else {
							otherIncCents = c
						}
					}
				}

				// distributions (required; nonnegative [0, $1B]; must equal items.distributions).
				var capDistCents int64
				capDistValid := false
				if rawCapDist, hasCapDist := capRaw["distributions"]; !hasCapDist {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      "capitalAccount.distributions",
						Message:    fmt.Sprintf("%s %s missing required field capitalAccount.distributions", receipt, formatRecordKey(parts)),
					})
				} else if !capNull["distributions"] {
					c, err := parseStoredNonNegativeUSD(rawCapDist, taxYearPositionMaxAmountCents)
					if err != nil {
						issues = append(issues, IntegrityIssue{
							Code:       "invalid_json",
							Collection: receipt,
							Key:        parts,
							Field:      "capitalAccount.distributions",
							Message:    fmt.Sprintf("%s %s field capitalAccount.distributions invalid: %v", receipt, formatRecordKey(parts), err),
						})
					} else {
						capDistCents = c
						capDistValid = true
						if itemsDistValid && capDistCents != itemsDistCents {
							issues = append(issues, IntegrityIssue{
								Code:       "invalid_json",
								Collection: receipt,
								Key:        parts,
								Field:      "capitalAccount.distributions",
								Message:    fmt.Sprintf("%s %s capitalAccount.distributions (%d cents) does not equal items.distributions (%d cents)", receipt, formatRecordKey(parts), capDistCents, itemsDistCents),
							})
						}
					}
				}

				// endingCapital (required; nonnegative for s_corp_1120s per IRC §1367(a)(2), signed for partnership_1065).
				var endCents int64
				endValid := false
				if rawEnd, hasEnd := capRaw["endingCapital"]; !hasEnd {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      "capitalAccount.endingCapital",
						Message:    fmt.Sprintf("%s %s missing required field capitalAccount.endingCapital", receipt, formatRecordKey(parts)),
					})
				} else if !capNull["endingCapital"] {
					var err error
					if isSCorp {
						endCents, err = parseStoredNonNegativeUSD(rawEnd, taxYearPositionMaxAmountCents)
					} else {
						endCents, err = parsePrivateBusinessK1SignedUSD(rawEnd)
					}
					if err != nil {
						issues = append(issues, IntegrityIssue{
							Code:       "invalid_json",
							Collection: receipt,
							Key:        parts,
							Field:      "capitalAccount.endingCapital",
							Message:    fmt.Sprintf("%s %s field capitalAccount.endingCapital invalid: %v", receipt, formatRecordKey(parts), err),
						})
					} else {
						endValid = true
					}
				}

				// Exact-cent Form 1065 Item L / Form 7203 rollforward identity:
				// beginning + contributions + currentYearNetIncomeLoss + otherIncreaseDecrease - distributions == ending.
				if begValid && contribValid && netIncValid && otherIncValid && capDistValid && endValid {
					expectedEnding := begCents + contribCents + netIncCents + otherIncCents - capDistCents
					if expectedEnding != endCents {
						issues = append(issues, IntegrityIssue{
							Code:       "invalid_json",
							Collection: receipt,
							Key:        parts,
							Field:      "capitalAccount.endingCapital",
							Message:    fmt.Sprintf("%s %s capitalAccount rollforward mismatch: expected %d cents, got %d cents", receipt, formatRecordKey(parts), expectedEnding, endCents),
						})
					}
				}
			}
		}
	}

	// 10. documentRefIds (optional array of strings, max 25 unique valid DocumentRef IDs, no nulls).
	if rawDocIDs, ok := rawFields["documentRefIds"]; ok && !nullField["documentRefIds"] {
		var docIDs []json.RawMessage
		if err := json.Unmarshal(rawDocIDs, &docIDs); err != nil {
			issues = append(issues, IntegrityIssue{
				Code:       "invalid_json",
				Collection: receipt,
				Key:        parts,
				Field:      "documentRefIds",
				Message:    fmt.Sprintf("%s %s documentRefIds must be an array", receipt, formatRecordKey(parts)),
			})
		} else {
			if len(docIDs) > privateBusinessK1MaxDocumentRefs {
				issues = append(issues, IntegrityIssue{
					Code:       "invalid_json",
					Collection: receipt,
					Key:        parts,
					Field:      "documentRefIds",
					Message:    fmt.Sprintf("%s %s documentRefIds exceeds maximum of %d entries", receipt, formatRecordKey(parts), privateBusinessK1MaxDocumentRefs),
				})
			}
			seenDocs := make(map[string]struct{}, len(docIDs))
			for i, rawID := range docIDs {
				field := fmt.Sprintf("documentRefIds[%d]", i)
				if bytes.Equal(bytes.TrimSpace(rawID), []byte("null")) {
					issues = append(issues, IntegrityIssue{
						Code:       "invalid_json",
						Collection: receipt,
						Key:        parts,
						Field:      field,
						Message:    fmt.Sprintf("%s %s %s must not be null", receipt, formatRecordKey(parts), field),
					})
					continue
				}
				var docID string
				if err := json.Unmarshal(rawID, &docID); err != nil || !isValidC6DocumentID(docID) {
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
		}
	}

	// 11. notes (optional string, max 2048 bytes, valid UTF-8, non-blank, secret-screened).
	if rawNotes, ok := rawFields["notes"]; ok && !nullField["notes"] {
		if iss := validateTaxYearOptionalNotesField(receipt, parts, "notes", rawNotes, taxYearPositionMaxNotesBytes); iss != nil {
			issues = append(issues, *iss)
		}
	}

	return issues
}
