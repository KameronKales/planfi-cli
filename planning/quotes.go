package planning

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/invest"
	"github.com/KameronKales/planfi-cli/internal/planwire"
	"github.com/KameronKales/planfi-cli/internal/storage"
	"github.com/KameronKales/planfi-cli/quotes"
)

// QuoteObservation records a USD price per share at its market observation time.
type QuoteObservation struct {
	Symbol string    `json:"symbol"`
	Price  UnitPrice `json:"price"`
	AsOf   time.Time `json:"asOf"`
	Source string    `json:"source"`
}

func (q *QuoteObservation) UnmarshalJSON(raw []byte) error {
	type fields QuoteObservation
	return contractjson.Object(raw, (*fields)(q))
}

func (q QuoteObservation) observation() (quotes.Quote, error) {
	symbol, err := quotes.NormalizeSymbol(q.Symbol)
	if err != nil {
		return quotes.Quote{}, contractjson.At("symbol", err)
	}
	price, err := planwire.ExactNumber(q.Price.String())
	if err != nil || price <= 0 {
		return quotes.Quote{}, contractjson.At("price", contractjson.At("amount", errors.New("supply a positive USD price within engine precision")))
	}
	if q.AsOf.IsZero() || q.AsOf.UTC().Year() < 1 || q.AsOf.UTC().Year() > 9999 {
		return quotes.Quote{}, contractjson.At("asOf", errors.New("supply a market observation timestamp"))
	}
	row, err := quotes.Validate(quotes.Quote{Symbol: symbol, Price: price, AsOf: q.AsOf, Source: q.Source})
	return row, contractjson.At("source", err)
}

// SaveQuotesRequest saves a batch of dated USD unit prices, optionally under a
// host-scoped StandingAuthorization grant.
type SaveQuotesRequest struct {
	Items        []QuoteObservation   `json:"items"`
	StandingAuth *StandingAuthContext `json:"standingAuth,omitempty"`
}

func (r *SaveQuotesRequest) UnmarshalJSON(raw []byte) error {
	type fields SaveQuotesRequest
	return contractjson.Object(raw, (*fields)(r))
}

// SaveQuotes atomically saves a batch of dated prices and returns the normalized
// committed observations. A stale observation rejects the batch.
func (h *Household) SaveQuotes(ctx context.Context, items []QuoteObservation) ([]QuoteObservation, error) {
	return h.SaveQuotesBatch(ctx, SaveQuotesRequest{Items: items})
}

// SaveQuotesBatch atomically saves a batch of dated prices with optional
// host-scoped standing authorization and exact-cent held-position mark-to-market
// materiality enforcement (ADR-0007 INV-0007-08).
func (h *Household) SaveQuotesBatch(ctx context.Context, req SaveQuotesRequest) ([]QuoteObservation, error) {
	usingStandingAuth, evalNow, err := prepareStandingAuthOp(h, req.StandingAuth)
	if err != nil {
		return nil, err
	}
	if len(req.Items) == 0 {
		return nil, contractjson.At("items", errors.New("supply at least one observation"))
	}
	rows := make([]quotes.Quote, len(req.Items))
	saved := make([]QuoteObservation, len(req.Items))
	seen := map[string]bool{}
	for i, item := range req.Items {
		row, err := item.observation()
		if err == nil && seen[row.Symbol] {
			err = contractjson.At("symbol", fmt.Errorf("duplicate quote for %s", row.Symbol))
		}
		if err != nil {
			return nil, contractjson.At("items", contractjson.At(strconv.Itoa(i), err))
		}
		price, err := ParseUnitPrice(strconv.FormatFloat(row.Price, 'f', -1, 64))
		if err != nil {
			return nil, contractjson.At("items", contractjson.At(strconv.Itoa(i), contractjson.At("price", contractjson.At("amount", err))))
		}
		seen[row.Symbol] = true
		rows[i] = row
		saved[i] = QuoteObservation{Symbol: row.Symbol, Price: price, AsOf: row.AsOf.UTC(), Source: row.Source}
	}
	err = h.db.Update(ctx, func(tx household.Writer) error {
		var (
			clock   resolvedStandingAuthClock
			evalRes EvaluateAuthorizationResult
			idemKey string
			targets []string
		)
		if usingStandingAuth {
			clock, err = resolveStandingAuthClockTx(tx, evalNow)
			if err != nil {
				return err
			}
			preState, stateErr := stateSummaryTx(tx)
			if stateErr != nil {
				return stateErr
			}
			impact, matErr := computeQuoteUpdateMaterialityTx(tx, saved)
			if matErr != nil {
				return matErr
			}
			symbols := make([]string, 0, len(saved))
			targets = make([]string, 0, len(saved))
			idemParts := make([]string, 0, len(saved)*3)
			var maxQuoteDate string
			for _, obs := range saved {
				symbols = append(symbols, obs.Symbol)
				targets = append(targets, "quote:"+obs.Symbol)
				qDate := obs.AsOf.UTC().Format(time.DateOnly)
				maxQuoteDate = maxISOString(maxQuoteDate, qDate)
				idemParts = append(idemParts, obs.Symbol, obs.Price.String(), obs.AsOf.UTC().Format(time.RFC3339Nano))
			}
			accounts, acctErr := nonArchivedAccountsHoldingSymbolsTx(tx, symbols)
			if acctErr != nil {
				return acctErr
			}
			idemKey = req.StandingAuth.IdempotencyKey
			if idemKey == "" {
				idemKey = standingAuthDefaultIdemKey("save-quotes", preState.Digest, idemParts...)
			}
			evalRes, err = evaluateStandingAuthForOpTx(tx, h.standingAuthScope, &clock, standingAuthOpEvalParams{
				StandingAuth:              req.StandingAuth,
				OperationClass:            StandingAuthClassQuoteUpdate,
				OperationName:             "save-quotes",
				DomainAsOf:                maxQuoteDate,
				Domains:                   []string{"quotes"},
				Accounts:                  accounts,
				Impact:                    &impact,
				IdempotencyKey:            idemKey,
				PreMutationSnapshotDigest: preState.Digest,
			})
			if err != nil {
				return err
			}
		}

		for i, row := range rows {
			if err := invest.SaveDatedQuote(tx, row); err != nil {
				if _, ok := InputPointer(err); ok {
					return contractjson.At("items", contractjson.At(strconv.Itoa(i), err))
				}
				return err
			}
		}

		if usingStandingAuth {
			impactVal, _ := evalRes.SingleOpImpact.Value()
			if _, useErr := recordStandingAuthUsageIdempotentTx(
				tx,
				clock,
				evalRes,
				h.standingAuthScope.ActorID,
				StandingAuthClassQuoteUpdate,
				"save-quotes",
				idemKey,
				impactVal,
				targets,
				"",
				"",
				"",
			); useErr != nil {
				return useErr
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return saved, nil
}

// Quotes reads saved dated observations in symbol order. An empty filter selects
// every dated quote. A requested symbol without a dated price returns household.ErrNotFound.
func (h *Household) Quotes(ctx context.Context, symbols []string) ([]QuoteObservation, error) {
	wanted := map[string]bool{}
	for i, raw := range symbols {
		symbol, err := quotes.NormalizeSymbol(raw)
		if err != nil {
			return nil, contractjson.At("symbols", contractjson.At(strconv.Itoa(i), err))
		}
		wanted[symbol] = true
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) ([]QuoteObservation, error) {
		records, err := storage.Scan(tx, "quote")
		if err != nil {
			return nil, err
		}
		result := []QuoteObservation{}
		for _, record := range records {
			symbol := record.Parts[0]
			if len(symbols) > 0 && !wanted[symbol] {
				continue
			}
			var item storage.Quote
			if err := json.Unmarshal(record.Value, &item); err != nil {
				return nil, err
			}
			if item.AsOf == nil {
				continue
			}
			stamp, err := time.Parse(time.RFC3339Nano, *item.AsOf)
			if err != nil {
				return nil, err
			}
			price, err := ParseUnitPrice(strconv.FormatFloat(item.Price, 'f', -1, 64))
			if err != nil {
				return nil, err
			}
			result = append(result, QuoteObservation{Symbol: symbol, Price: price, AsOf: stamp.UTC(), Source: item.Source})
			delete(wanted, symbol)
		}
		for symbol := range wanted {
			return nil, fmt.Errorf("no dated quote for %s: %w", symbol, household.ErrNotFound)
		}
		return result, nil
	})
}
