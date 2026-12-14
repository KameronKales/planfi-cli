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
	registerOperationDispatcher(dispatchUpcomingCardStatements)
	registerOperationSchema("upcoming-card-statements", upcomingCardStatementsSchema)
}

func dispatchUpcomingCardStatements(ctx context.Context, path, op string, raw []byte) (any, error, bool) {
	if op != "upcoming-card-statements" {
		return nil, nil, false
	}
	var q upcomingCardStatementsRequest
	if err := contractjson.Object(raw, &q); err != nil {
		return nil, err, true
	}
	res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) {
		return h.UpcomingCardStatements(ctx, q.PaymentMonth)
	})
	return res, err, true
}

func upcomingCardStatementsSchema(root schema, request bool) {
	if request {
		fields := root["properties"].(schema)
		fields["paymentMonth"] = schema{"type": "string", "pattern": `^(19[0-9]{2}|20[0-9]{2}|21[0-9]{2})-(0[1-9]|1[0-2])$`}
		return
	}
	fields := root["items"].(schema)["properties"].(schema)
	fields["statementCloseDate"] = schema{"type": "string", "format": "date"}
	fields["paymentDate"] = schema{"type": "string", "format": "date"}
}
