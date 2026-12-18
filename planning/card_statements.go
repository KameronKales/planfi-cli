package planning

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/budget"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
)

const maxCardAuthorizedUsers = 20

// UpcomingCardStatement identifies a statement's close and payment dates.
// StatementEntered is true for any booked total, including zero.
type UpcomingCardStatement struct {
	CardID             string `json:"cardId"`
	Name               string `json:"name"`
	StatementCloseDate string `json:"statementCloseDate"`
	PaymentDate        string `json:"paymentDate"`
	StatementEntered   bool   `json:"statementEntered"`
}

// UpcomingCardStatements reads the saved card cycles for a payment month
// (YYYY-MM), ordered by statement close date and then card ID.
func (h *Household) UpcomingCardStatements(ctx context.Context, paymentMonth string) ([]UpcomingCardStatement, error) {
	month, err := time.Parse("2006-01", paymentMonth)
	if err != nil || month.Year() < 1900 || month.Year() > 2199 {
		return nil, contractjson.At("paymentMonth", errors.New("use a payment month YYYY-MM from 1900 through 2199"))
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) ([]UpcomingCardStatement, error) {
		plan, err := budget.Records(ctx, tx)
		if err != nil {
			return nil, err
		}
		payments := plan.CardPayments(month)
		out := make([]UpcomingCardStatement, 0, len(payments))
		for _, p := range payments {
			out = append(out, UpcomingCardStatement{
				CardID: p.CardID, Name: p.Name, StatementCloseDate: p.Close,
				PaymentDate: p.Due, StatementEntered: p.Entered,
			})
		}
		slices.SortFunc(out, func(a, b UpcomingCardStatement) int {
			return cmp.Or(cmp.Compare(a.StatementCloseDate, b.StatementCloseDate), cmp.Compare(a.CardID, b.CardID))
		})
		return out, nil
	})
}

// SaveCardRequest creates or updates a Budget card closing and payment schedule.
// Omit Revision to create; supply the current Revision to edit.
type SaveCardRequest struct {
	ID                       string   `json:"id"`
	Name                     string   `json:"name"`
	ClosingDay               int      `json:"closingDay"`
	PaymentDay               int      `json:"paymentDay"`
	AutopayAccountID         string   `json:"autopayAccountId,omitempty"`
	PrimaryHolderEntityRef   string   `json:"primaryHolderEntityRef,omitempty"`
	AuthorizedUserEntityRefs []string `json:"authorizedUserEntityRefs,omitempty"`
	Revision                 Revision `json:"revision,omitempty"`
}

func (q *SaveCardRequest) UnmarshalJSON(raw []byte) error {
	type wire SaveCardRequest
	return contractjson.Object(raw, (*wire)(q))
}

// SavedCard is a saved Budget card schedule and its current write revision.
type SavedCard struct {
	ID                       string   `json:"id"`
	Name                     string   `json:"name"`
	ClosingDay               int      `json:"closingDay"`
	PaymentDay               int      `json:"paymentDay"`
	AutopayAccountID         string   `json:"autopayAccountId,omitempty"`
	PrimaryHolderEntityRef   string   `json:"primaryHolderEntityRef,omitempty"`
	AuthorizedUserEntityRefs []string `json:"authorizedUserEntityRefs,omitempty"`
	Revision                 Revision `json:"revision"`
}

func presentSavedCard(saved budget.SavedCard) SavedCard {
	var authorized []string
	if len(saved.AuthorizedUserEntityRefs) > 0 {
		authorized = slices.Clone(saved.AuthorizedUserEntityRefs)
		slices.Sort(authorized)
	}
	return SavedCard{
		ID:                       saved.ID,
		Name:                     saved.Name,
		ClosingDay:               saved.CloseDay,
		PaymentDay:               saved.DueDay,
		AutopayAccountID:         saved.AutopayAccountID,
		PrimaryHolderEntityRef:   saved.PrimaryHolderEntityRef,
		AuthorizedUserEntityRefs: authorized,
		Revision:                 Revision(saved.Revision),
	}
}

func validateActivePersonEntity(tx household.Reader, ref AssetRef) error {
	_, entityID, err := ref.Split()
	if err != nil {
		return err
	}
	_, env, err := readActiveHouseholdEntity(tx, entityID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return contractjson.Invalid(fmt.Errorf("household entity %q does not exist or is archived", entityID))
		}
		return err
	}
	if env.Payload.Kind != HouseholdEntityPerson {
		return contractjson.Invalid(fmt.Errorf("household entity %q has kind %q; card holder must be kind %q", entityID, env.Payload.Kind, HouseholdEntityPerson))
	}
	return nil
}

// ListCards returns all saved Budget cards in ascending card ID order.
// Returns an empty non-nil slice when no cards exist.
func (h *Household) ListCards(ctx context.Context) ([]SavedCard, error) {
	return transaction(ctx, h.db.View, func(tx household.Reader) ([]SavedCard, error) {
		plan, err := budget.Records(ctx, tx)
		if err != nil {
			return nil, err
		}
		out := make([]SavedCard, 0, len(plan.Cards))
		for _, c := range plan.Cards {
			out = append(out, presentSavedCard(c))
		}
		slices.SortFunc(out, func(a, b SavedCard) int {
			return cmp.Compare(a.ID, b.ID)
		})
		return out, nil
	})
}

// SaveCard creates or updates a Budget card schedule. Supply the current
// revision to update an existing card; stale revisions fail with ErrRevisionConflict.
func (h *Household) SaveCard(ctx context.Context, q SaveCardRequest) (SavedCard, error) {
	return transaction(ctx, h.db.Update, func(tx household.Writer) (SavedCard, error) {
		card := budget.Card{
			ID:               q.ID,
			Name:             q.Name,
			CloseDay:         q.ClosingDay,
			DueDay:           q.PaymentDay,
			AutopayAccountID: q.AutopayAccountID,
		}
		if err := card.Validate(); err != nil {
			return SavedCard{}, err
		}
		var primaryRef AssetRef
		if q.PrimaryHolderEntityRef != "" {
			canonical, err := validateEntityRef(AssetRef(q.PrimaryHolderEntityRef))
			if err != nil {
				return SavedCard{}, contractjson.At("primaryHolderEntityRef", err)
			}
			if err := validateActivePersonEntity(tx, canonical); err != nil {
				if errors.Is(err, ErrInvalidInput) {
					return SavedCard{}, contractjson.At("primaryHolderEntityRef", err)
				}
				return SavedCard{}, err
			}
			primaryRef = canonical
		}
		if len(q.AuthorizedUserEntityRefs) > maxCardAuthorizedUsers {
			return SavedCard{}, contractjson.At("authorizedUserEntityRefs", fmt.Errorf("authorizedUserEntityRefs exceeds maximum of %d entries", maxCardAuthorizedUsers))
		}
		var authorized []string
		if len(q.AuthorizedUserEntityRefs) > 0 {
			seen := make(map[AssetRef]struct{}, len(q.AuthorizedUserEntityRefs))
			authorized = make([]string, 0, len(q.AuthorizedUserEntityRefs))
			for i, raw := range q.AuthorizedUserEntityRefs {
				canonical, err := validateEntityRef(AssetRef(raw))
				if err != nil {
					return SavedCard{}, contractjson.At("authorizedUserEntityRefs", contractjson.At(strconv.Itoa(i), err))
				}
				if primaryRef != "" && canonical == primaryRef {
					return SavedCard{}, contractjson.At("authorizedUserEntityRefs", contractjson.At(strconv.Itoa(i), fmt.Errorf("authorizedUserEntityRef %q must not duplicate primaryHolderEntityRef", canonical)))
				}
				if _, dup := seen[canonical]; dup {
					return SavedCard{}, contractjson.At("authorizedUserEntityRefs", contractjson.At(strconv.Itoa(i), fmt.Errorf("duplicate authorizedUserEntityRef %q", canonical)))
				}
				if err := validateActivePersonEntity(tx, canonical); err != nil {
					if errors.Is(err, ErrInvalidInput) {
						return SavedCard{}, contractjson.At("authorizedUserEntityRefs", contractjson.At(strconv.Itoa(i), err))
					}
					return SavedCard{}, err
				}
				seen[canonical] = struct{}{}
				authorized = append(authorized, canonical.String())
			}
			slices.Sort(authorized)
		}
		card.PrimaryHolderEntityRef = primaryRef.String()
		card.AuthorizedUserEntityRefs = authorized
		saved, err := budget.SaveCard(ctx, tx, budget.SavedCard{
			Card:     card,
			Revision: q.Revision.String(),
		})
		if err != nil {
			return SavedCard{}, err
		}
		return presentSavedCard(saved), nil
	})
}

// SaveCardStatementRequest books or revises a full card statement total in its
// payment month (YYYY-MM). An explicit $0.00 amount marks the statement entered.
// Omit Revision to create; supply the current Revision to edit.
type SaveCardStatementRequest struct {
	CardID              string   `json:"cardId"`
	PaymentMonth        string   `json:"paymentMonth"`
	Amount              USD      `json:"amount"`
	PurchaseDate        string   `json:"purchaseDate,omitempty"`
	PurchaseAmount      *USD     `json:"purchaseAmount,omitempty"`
	ExtraordinaryAmount *USD     `json:"extraordinaryAmount,omitempty"`
	Revision            Revision `json:"revision,omitempty"`
}

func (q *SaveCardStatementRequest) UnmarshalJSON(raw []byte) error {
	type wire SaveCardStatementRequest
	return contractjson.Object(raw, (*wire)(q))
}

// SavedCardStatement is a booked Budget card statement, its preserved billing
// and payment dates, and its current write revision.
type SavedCardStatement struct {
	ID                  string   `json:"id"`
	CardID              string   `json:"cardId"`
	Name                string   `json:"name"`
	PaymentMonth        string   `json:"paymentMonth"`
	StatementCloseDate  string   `json:"statementCloseDate"`
	PaymentDate         string   `json:"paymentDate"`
	Amount              USD      `json:"amount"`
	PurchaseDate        string   `json:"purchaseDate,omitempty"`
	PurchaseAmount      *USD     `json:"purchaseAmount,omitempty"`
	ExtraordinaryAmount USD      `json:"extraordinaryAmount"`
	Revision            Revision `json:"revision"`
}

// SaveCardStatement books or revises a card statement total in its payment month.
// A booked statement replaces that payment month's estimate once, allows explicit
// zero, preserves booked close, payment and purchase dates on edits, and debits
// cash on PaymentDate rather than StatementCloseDate.
func (h *Household) SaveCardStatement(ctx context.Context, q SaveCardStatementRequest) (SavedCardStatement, error) {
	input := budget.CardStatementInput{
		CardID:   q.CardID,
		Month:    q.PaymentMonth,
		Amount:   q.Amount.Cents(),
		Purchase: q.PurchaseDate,
		Revision: q.Revision.String(),
	}
	if q.PurchaseAmount != nil {
		v := q.PurchaseAmount.Cents()
		input.PurchaseAmount = &v
	}
	if q.ExtraordinaryAmount != nil {
		v := q.ExtraordinaryAmount.Cents()
		input.Extra = &v
	}
	return transaction(ctx, h.db.Update, func(tx household.Writer) (SavedCardStatement, error) {
		saved, err := budget.SaveCardStatement(ctx, tx, input)
		if err != nil {
			return SavedCardStatement{}, err
		}
		out := SavedCardStatement{
			ID:                  saved.ID,
			CardID:              saved.Statement.CardID,
			Name:                saved.Name,
			PaymentMonth:        saved.Start[:7],
			StatementCloseDate:  saved.Statement.Close,
			PaymentDate:         saved.Start,
			Amount:              USDFromCents(saved.Amount),
			PurchaseDate:        saved.Statement.Purchase,
			ExtraordinaryAmount: USDFromCents(saved.ExtraordinaryCents()),
			Revision:            Revision(saved.Revision),
		}
		if saved.Statement.Purchase != "" {
			amt := USDFromCents(saved.PurchaseAmountCents())
			out.PurchaseAmount = &amt
		}
		return out, nil
	})
}
