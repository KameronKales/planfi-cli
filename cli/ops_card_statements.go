package cli

import (
	"context"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/planning"
)

type upcomingCardStatementsRequest struct {
	PaymentMonth string `json:"paymentMonth"`
}

func init() {
	registerOperation(operation[upcomingCardStatementsRequest, []planning.UpcomingCardStatement](
		"budget", "upcoming-card-statements",
		"Read statement closing dates, payment dates and booking status for a Budget payment month.", "read",
	))
	registerOperation(operation[struct{}, []planning.SavedCard](
		"budget", "list-cards",
		"List saved Budget cards and their operational metadata in ascending ID order.", "read",
	))
	registerOperation(operation[planning.SaveCardRequest, planning.SavedCard](
		"budget", "save-card",
		"Create or revise a Budget card's closing, payment, autopay, and holder metadata.", "write",
	))
	registerOperation(operation[planning.SaveCardStatementRequest, planning.SavedCardStatement](
		"budget", "save-card-statement",
		"Book or revise a full Budget card statement total in its payment month.", "write",
	))
	registerOperationDispatcher(dispatchCardStatementOps)
	registerOperationSchema("upcoming-card-statements", upcomingCardStatementsSchema)
	registerOperationSchema("list-cards", listCardsSchema)
	registerOperationSchema("save-card", saveCardSchema)
	registerOperationSchema("save-card-statement", saveCardStatementSchema)
}

func dispatchCardStatementOps(ctx context.Context, path, op string, raw []byte) (any, error, bool) {
	switch op {
	case "upcoming-card-statements":
		var q upcomingCardStatementsRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) {
			return h.UpcomingCardStatements(ctx, q.PaymentMonth)
		})
		return res, err, true
	case "list-cards":
		var q struct{}
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(withReadOnlyHousehold(ctx), path, func(h *planning.Household) (any, error) {
			return h.ListCards(ctx)
		})
		return res, err, true
	case "save-card":
		var q planning.SaveCardRequest
		if err := decodeContractObjectJSON(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) {
			return h.SaveCard(ctx, q)
		})
		return res, err, true
	case "save-card-statement":
		var q planning.SaveCardStatementRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) {
			return h.SaveCardStatement(ctx, q)
		})
		return res, err, true
	default:
		return nil, nil, false
	}
}

const (
	cardSlugPattern    = `^[a-z0-9][a-z0-9-]{0,63}$`
	cardMonthPattern   = `^(19[0-9]{2}|20[0-9]{2}|21[0-9]{2})-(0[1-9]|1[0-2])$`
	statementIDPattern = `^@statement/[a-z0-9][a-z0-9-]{0,63}/[0-9]{4}-[0-9]{2}$`
)

func upcomingCardStatementsSchema(root schema, request bool) {
	if request {
		fields := root["properties"].(schema)
		fields["paymentMonth"] = schema{"type": "string", "pattern": cardMonthPattern}
		return
	}
	fields := root["items"].(schema)["properties"].(schema)
	fields["statementCloseDate"] = schema{"type": "string", "format": "date"}
	fields["paymentDate"] = schema{"type": "string", "format": "date"}
}

func refineCardObjectSchema(target schema, request bool) {
	fields := target["properties"].(schema)
	fields["id"] = schema{"type": "string", "pattern": cardSlugPattern, "description": "Stable lowercase card slug."}
	if request {
		fields["name"] = schema{"type": "string", "minLength": 1, "maxLength": 160, "pattern": `\S`, "description": "Card display name."}
	} else {
		fields["name"] = schema{"type": "string", "minLength": 1, "maxLength": 160}
	}
	fields["closingDay"] = schema{"type": "integer", "minimum": 1, "maximum": 31, "description": "Monthly statement closing day from 1 to 31."}
	fields["paymentDay"] = schema{"type": "integer", "minimum": 1, "maximum": 31, "description": "Payment day in the following calendar month from 1 to 31."}
	fields["autopayAccountId"] = schema{
		"type":        "string",
		"pattern":     realEstateSlugPattern,
		"description": "Optional checking/operating account slug used to autopay this card.",
	}
	fields["primaryHolderEntityRef"] = schema{
		"type":        "string",
		"pattern":     ownershipEntityRefPattern,
		"description": "Optional canonical C1 entity:<id> reference for the active person who is primary cardholder.",
	}
	fields["authorizedUserEntityRefs"] = schema{
		"type":        "array",
		"maxItems":    20,
		"uniqueItems": true,
		"items":       ownershipEntityRefSchema(),
		"description": "Optional list of up to 20 unique canonical C1 entity:<id> references for active authorized users (excluding primaryHolderEntityRef).",
	}
}

func listCardsSchema(root schema, request bool) {
	if request {
		return
	}
	refineCardObjectSchema(root["items"].(schema), false)
}

func saveCardSchema(root schema, request bool) {
	refineCardObjectSchema(root, request)
}

func saveCardStatementSchema(root schema, request bool) {
	fields := root["properties"].(schema)
	fields["cardId"] = schema{"type": "string", "pattern": cardSlugPattern, "description": "Saved card slug."}
	fields["paymentMonth"] = schema{"type": "string", "pattern": cardMonthPattern, "description": "YYYY-MM when cash leaves the account."}
	amountSchema := nonNegativeUSDSchema()
	amountSchema["description"] = "Full statement total in USD; explicit $0.00 is allowed."
	fields["amount"] = amountSchema
	purchaseAmountSchema := nonNegativeUSDSchema()
	purchaseAmountSchema["description"] = "Optional portion committed on purchaseDate, up to amount. Requires purchaseDate."
	fields["purchaseAmount"] = purchaseAmountSchema
	extraAmountSchema := nonNegativeUSDSchema()
	extraAmountSchema["description"] = "Optional portion in addition to the ordinary allowance, up to amount."
	fields["extraordinaryAmount"] = extraAmountSchema
	fields["purchaseDate"] = schema{"type": "string", "format": "date", "description": "Optional date (YYYY-MM-DD) of a specific purchase in this statement cycle."}
	if !request {
		fields["id"] = schema{"type": "string", "pattern": statementIDPattern}
		fields["name"] = schema{"type": "string", "minLength": 1, "maxLength": 160}
		fields["statementCloseDate"] = schema{"type": "string", "format": "date"}
		fields["paymentDate"] = schema{"type": "string", "format": "date"}
	}
}
