package planning

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"hash"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

// DomainState summarizes one logical household domain's record count and content digest.
type DomainState struct {
	Count  int    `json:"count"`
	Digest string `json:"digest"`
}

// HouseholdState is a snapshot-consistent summary of revision and content markers across
// all household domains, suitable for incremental UI cache invalidation.
type HouseholdState struct {
	Digest                 string              `json:"digest"`
	Budget                 DomainState         `json:"budget"`
	BudgetCursor           int64               `json:"budgetCursor"`
	Bank                   DomainState         `json:"bank"`
	Envelopes              DomainState         `json:"envelopes"`
	Loans                  DomainState         `json:"loans"`
	Scenarios              DomainState         `json:"scenarios"`
	ScenarioRevisions      map[string]Revision `json:"scenarioRevisions"`
	Accounts               DomainState         `json:"accounts"`
	AccountRevisions       map[string]Revision `json:"accountRevisions"`
	Quotes                 DomainState         `json:"quotes"`
	LatestQuoteAsOf        *time.Time          `json:"latestQuoteAsOf,omitempty"`
	Currency               DomainState         `json:"currency"`
	ReportingCurrency      string              `json:"reportingCurrency"`
	Reference              DomainState         `json:"reference"`
	Reviews                DomainState         `json:"reviews"`
	HouseholdEntities      DomainState         `json:"householdEntities"`
	EstateInstruments      DomainState         `json:"estateInstruments"`
	OwnershipEdges         DomainState         `json:"ownershipEdges"`
	Documents              DomainState         `json:"documents"`
	Advisors               DomainState         `json:"advisors"`
	OtherAssets            DomainState         `json:"otherAssets"`
	InsurancePolicies      DomainState         `json:"insurancePolicies"`
	HouseholdMandate       DomainState         `json:"householdMandate"`
	ChangeProposals        DomainState         `json:"changeProposals"`
	DecisionRecords        DomainState         `json:"decisionRecords"`
	ExceptionStates        DomainState         `json:"exceptionStates"`
	MonthlyCloses          DomainState         `json:"monthlyCloses"`
	DataSources            DomainState         `json:"dataSources"`
	SyncCoverages          DomainState         `json:"syncCoverages"`
	SourceRecords          DomainState         `json:"sourceRecords"`
	HouseholdGoals         DomainState         `json:"householdGoals"`
	HouseholdLifeEvents    DomainState         `json:"householdLifeEvents"`
	BaselinePlans          DomainState         `json:"baselinePlans"`
	TaxYearPositions       DomainState         `json:"taxYearPositions"`
	PrivateBusinessK1s     DomainState         `json:"privateBusinessK1s"`
	EvidenceRefs           DomainState         `json:"evidenceRefs"`
	ExtractionIntakes      DomainState         `json:"extractionIntakes"`
	ClosePolicy            DomainState         `json:"closePolicy"`
	StandingAuthorizations DomainState         `json:"standingAuthorizations"`
	StandingAuthUsages     DomainState         `json:"standingAuthUsages"`
}

var emptyDomainState = newDomainHasher().finish()

type householdStateDomainSpec struct {
	name     string
	optional bool
	get      func(HouseholdState) DomainState
}

// householdStateDomains is the single canonical ordered registry of all 35
// HouseholdState domains. Both overall digest computation and incremental
// change / legacy-token compatibility derive from this table so adding a
// post-base domain requires one entry with optional: true rather than a
// linear chain of legacy digest helpers.
var householdStateDomains = []householdStateDomainSpec{
	// 17 original base domains (never omitted from overall digest).
	{name: "budget", optional: false, get: func(s HouseholdState) DomainState { return s.Budget }},
	{name: "bank", optional: false, get: func(s HouseholdState) DomainState { return s.Bank }},
	{name: "envelopes", optional: false, get: func(s HouseholdState) DomainState { return s.Envelopes }},
	{name: "loans", optional: false, get: func(s HouseholdState) DomainState { return s.Loans }},
	{name: "scenarios", optional: false, get: func(s HouseholdState) DomainState { return s.Scenarios }},
	{name: "accounts", optional: false, get: func(s HouseholdState) DomainState { return s.Accounts }},
	{name: "quotes", optional: false, get: func(s HouseholdState) DomainState { return s.Quotes }},
	{name: "currency", optional: false, get: func(s HouseholdState) DomainState { return s.Currency }},
	{name: "reference", optional: false, get: func(s HouseholdState) DomainState { return s.Reference }},
	{name: "reviews", optional: false, get: func(s HouseholdState) DomainState { return s.Reviews }},
	{name: "householdEntities", optional: false, get: func(s HouseholdState) DomainState { return s.HouseholdEntities }},
	{name: "estateInstruments", optional: false, get: func(s HouseholdState) DomainState { return s.EstateInstruments }},
	{name: "ownershipEdges", optional: false, get: func(s HouseholdState) DomainState { return s.OwnershipEdges }},
	{name: "documents", optional: false, get: func(s HouseholdState) DomainState { return s.Documents }},
	{name: "advisors", optional: false, get: func(s HouseholdState) DomainState { return s.Advisors }},
	{name: "otherAssets", optional: false, get: func(s HouseholdState) DomainState { return s.OtherAssets }},
	{name: "insurancePolicies", optional: false, get: func(s HouseholdState) DomainState { return s.InsurancePolicies }},
	// 18 post-base optional domains (omittable in older or out-of-order capability tokens when empty).
	{name: "householdMandate", optional: true, get: func(s HouseholdState) DomainState { return s.HouseholdMandate }},
	{name: "changeProposals", optional: true, get: func(s HouseholdState) DomainState { return s.ChangeProposals }},
	{name: "decisionRecords", optional: true, get: func(s HouseholdState) DomainState { return s.DecisionRecords }},
	{name: "exceptionStates", optional: true, get: func(s HouseholdState) DomainState { return s.ExceptionStates }},
	{name: "monthlyCloses", optional: true, get: func(s HouseholdState) DomainState { return s.MonthlyCloses }},
	{name: "dataSources", optional: true, get: func(s HouseholdState) DomainState { return s.DataSources }},
	{name: "syncCoverages", optional: true, get: func(s HouseholdState) DomainState { return s.SyncCoverages }},
	{name: "sourceRecords", optional: true, get: func(s HouseholdState) DomainState { return s.SourceRecords }},
	{name: "householdGoals", optional: true, get: func(s HouseholdState) DomainState { return s.HouseholdGoals }},
	{name: "householdLifeEvents", optional: true, get: func(s HouseholdState) DomainState { return s.HouseholdLifeEvents }},
	{name: "baselinePlans", optional: true, get: func(s HouseholdState) DomainState { return s.BaselinePlans }},
	{name: "taxYearPositions", optional: true, get: func(s HouseholdState) DomainState { return s.TaxYearPositions }},
	{name: "privateBusinessK1s", optional: true, get: func(s HouseholdState) DomainState { return s.PrivateBusinessK1s }},
	{name: "evidenceRefs", optional: true, get: func(s HouseholdState) DomainState { return s.EvidenceRefs }},
	{name: "extractionIntakes", optional: true, get: func(s HouseholdState) DomainState { return s.ExtractionIntakes }},
	{name: "closePolicy", optional: true, get: func(s HouseholdState) DomainState { return s.ClosePolicy }},
	{name: "standingAuthorizations", optional: true, get: func(s HouseholdState) DomainState { return s.StandingAuthorizations }},
	{name: "standingAuthUsages", optional: true, get: func(s HouseholdState) DomainState { return s.StandingAuthUsages }},
}

func computeHouseholdOverallDigest(state HouseholdState) string {
	overall := sha256.New()
	for _, d := range householdStateDomains {
		fmt.Fprintf(overall, "%s=%s\n", d.name, d.get(state).Digest)
	}
	return hex.EncodeToString(overall.Sum(nil))
}

type domainHasher struct {
	sum   hash.Hash
	count int
}

func newDomainHasher() *domainHasher {
	return &domainHasher{sum: sha256.New()}
}

func (h *domainHasher) add(collection string, row household.Record) {
	h.count++
	fmt.Fprintf(h.sum, "%s\x00%d\x00", collection, len(row.Parts))
	for _, part := range row.Parts {
		fmt.Fprintf(h.sum, "%d:%s\x00", len(part), part)
	}
	val := canonicalJSON(row.Value)
	fmt.Fprintf(h.sum, "%d:", len(val))
	h.sum.Write(val)
	h.sum.Write([]byte{'\n'})
}

func (h *domainHasher) finish() DomainState {
	return DomainState{Count: h.count, Digest: hex.EncodeToString(h.sum.Sum(nil))}
}

func hashDomain(tx household.Reader, collections ...string) (DomainState, error) {
	h := newDomainHasher()
	for _, collection := range collections {
		rows, err := storage.Scan(tx, collection)
		if err != nil {
			return DomainState{}, err
		}
		for _, row := range rows {
			h.add(collection, row)
		}
	}
	return h.finish(), nil
}

// classifyBudgetKey partitions v1/budget records by @-prefix into Bank, Envelopes,
// Loans, and core Budget domains so mutations to one domain do not invalidate sibling caches.
func classifyBudgetKey(id string) string {
	switch {
	case strings.HasPrefix(id, "@bank/"),
		strings.HasPrefix(id, "@bank-csv-reference/"),
		strings.HasPrefix(id, "@bank-correction/"),
		strings.HasPrefix(id, "@bank-balance/"),
		strings.HasPrefix(id, "@bank-close/"),
		strings.HasPrefix(id, "@merchant-rule/"):
		return "bank"
	case strings.HasPrefix(id, "@envelope/"),
		strings.HasPrefix(id, "@spending-target/"):
		return "envelopes"
	case strings.HasPrefix(id, "@lender-loan/"),
		strings.HasPrefix(id, "@escrow/"),
		strings.HasPrefix(id, "@reimbursement/"):
		return "loans"
	default:
		return "budget"
	}
}

func latestBudgetCursor(tx household.Reader) (int64, error) {
	rows, err := tx.Scan("v1/history", household.ScanOptions{Reverse: true, Limit: 1})
	if err != nil || len(rows) == 0 {
		return 0, err
	}
	if len(rows[0].Parts) == 0 {
		return 0, nil
	}
	return strconv.ParseInt(rows[0].Parts[0], 10, 64)
}

// canonicalJSON normalizes JSON object key ordering and omits null object fields
// so equivalent storage records produce identical digests across memory, SQLite,
// PostgreSQL, and storage.Copy. Non-JSON payloads are returned unchanged.
func canonicalJSON(raw []byte) []byte {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return raw
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return raw
	}
	v = stripNullObjectFields(v)
	out, err := json.Marshal(v)
	if err != nil {
		return raw
	}
	return out
}

func stripNullObjectFields(v any) any {
	switch x := v.(type) {
	case map[string]any:
		cleaned := make(map[string]any, len(x))
		for k, val := range x {
			if val == nil {
				continue
			}
			cleaned[k] = stripNullObjectFields(val)
		}
		return cleaned
	case []any:
		for i, item := range x {
			x[i] = stripNullObjectFields(item)
		}
		return x
	default:
		return v
	}
}

// StateSummary reads deterministic revision and content markers across all household
// domains inside a single consistent snapshot transaction.
func (h *Household) StateSummary(ctx context.Context) (HouseholdState, error) {
	return transaction(ctx, h.db.View, stateSummaryTx)
}

func stateSummaryTx(tx household.Reader) (HouseholdState, error) {
	var err error
	state := HouseholdState{
		ScenarioRevisions: map[string]Revision{},
		AccountRevisions:  map[string]Revision{},
	}

	// Partition v1/budget records into Budget, Bank, Envelopes, and Loans domains.
	budgetRows, err := storage.Scan(tx, "budget")
	if err != nil {
		return HouseholdState{}, err
	}
	budgetHash := newDomainHasher()
	bankHash := newDomainHasher()
	envelopesHash := newDomainHasher()
	loansHash := newDomainHasher()
	for _, row := range budgetRows {
		id := ""
		if len(row.Parts) > 0 {
			id = row.Parts[0]
		}
		switch classifyBudgetKey(id) {
		case "bank":
			bankHash.add("budget", row)
		case "envelopes":
			envelopesHash.add("budget", row)
		case "loans":
			loansHash.add("budget", row)
		default:
			budgetHash.add("budget", row)
		}
	}
	state.Budget = budgetHash.finish()
	state.Bank = bankHash.finish()
	state.Envelopes = envelopesHash.finish()
	state.Loans = loansHash.finish()

	if state.BudgetCursor, err = latestBudgetCursor(tx); err != nil {
		return HouseholdState{}, err
	}
	if state.Scenarios, err = hashDomain(tx, "scenario", "assumption", "account"); err != nil {
		return HouseholdState{}, err
	}
	headers, err := storage.ScenarioHeaders(tx, true)
	if err != nil {
		return HouseholdState{}, err
	}
	for _, header := range headers {
		state.ScenarioRevisions[header.ID] = RevisionFromInt64(header.Revision)
	}

	accountsHash := newDomainHasher()
	invRows, err := storage.Scan(tx, "inventory")
	if err != nil {
		return HouseholdState{}, err
	}
	for _, row := range invRows {
		accountsHash.add("inventory", row)
		var rec inventoryRecord
		if err := json.Unmarshal(row.Value, &rec); err != nil {
			return HouseholdState{}, err
		}
		if len(row.Parts) > 0 {
			state.AccountRevisions[row.Parts[0]] = RevisionFromInt64(rec.Revision)
		}
	}
	for _, collection := range []string{"valuation", "investflow"} {
		rows, err := storage.Scan(tx, collection)
		if err != nil {
			return HouseholdState{}, err
		}
		for _, row := range rows {
			accountsHash.add(collection, row)
		}
	}
	state.Accounts = accountsHash.finish()

	quoteRows, err := storage.Scan(tx, "quote")
	if err != nil {
		return HouseholdState{}, err
	}
	quoteHash := newDomainHasher()
	for _, row := range quoteRows {
		quoteHash.add("quote", row)
		var item storage.Quote
		if err := json.Unmarshal(row.Value, &item); err != nil {
			return HouseholdState{}, err
		}
		if item.AsOf == nil || strings.TrimSpace(*item.AsOf) == "" {
			continue
		}
		stamp, err := time.Parse(time.RFC3339Nano, *item.AsOf)
		if err != nil {
			return HouseholdState{}, err
		}
		utc := stamp.UTC()
		if state.LatestQuoteAsOf == nil || utc.After(*state.LatestQuoteAsOf) {
			t := utc
			state.LatestQuoteAsOf = &t
		}
	}
	state.Quotes = quoteHash.finish()

	if state.Currency, err = hashDomain(tx, "currency"); err != nil {
		return HouseholdState{}, err
	}
	if state.ReportingCurrency, err = reportingCurrency(tx); err != nil {
		return HouseholdState{}, err
	}
	if state.Reference, err = hashDomain(tx, "reference"); err != nil {
		return HouseholdState{}, err
	}
	if state.Reviews, err = hashDomain(tx, "review", "dataset", "transfer", "statement"); err != nil {
		return HouseholdState{}, err
	}
	if state.HouseholdEntities, err = hashDomain(tx, "householdentity", "householdentityrev"); err != nil {
		return HouseholdState{}, err
	}
	if state.EstateInstruments, err = hashDomain(tx, "estateinstrument", "estateinstrumentrev"); err != nil {
		return HouseholdState{}, err
	}
	if state.OwnershipEdges, err = hashDomain(tx, "ownershipedge", "ownershipedgerev"); err != nil {
		return HouseholdState{}, err
	}
	if state.Documents, err = hashDomain(tx, "documentref"); err != nil {
		return HouseholdState{}, err
	}
	if state.Advisors, err = hashDomain(tx, "advisorcontact"); err != nil {
		return HouseholdState{}, err
	}
	if state.OtherAssets, err = hashDomain(tx, "otherasset"); err != nil {
		return HouseholdState{}, err
	}
	if state.InsurancePolicies, err = hashDomain(tx, "insurancepolicy"); err != nil {
		return HouseholdState{}, err
	}
	if state.HouseholdMandate, err = hashDomain(tx, householdMandateCollection); err != nil {
		return HouseholdState{}, err
	}
	if state.ChangeProposals, err = hashDomain(tx, changeProposalCollection); err != nil {
		return HouseholdState{}, err
	}
	if state.DecisionRecords, err = hashDomain(tx, decisionRecordCollection); err != nil {
		return HouseholdState{}, err
	}
	if state.ExceptionStates, err = hashDomain(tx, exceptionStateCollection); err != nil {
		return HouseholdState{}, err
	}
	if state.MonthlyCloses, err = hashDomain(tx, strings.TrimPrefix(monthlyCloseCollection, "v1/")); err != nil {
		return HouseholdState{}, err
	}
	if state.DataSources, err = hashDomain(tx, strings.TrimPrefix(dataSourceCollection, "v1/")); err != nil {
		return HouseholdState{}, err
	}
	if state.SyncCoverages, err = hashDomain(tx, strings.TrimPrefix(syncCoverageCollection, "v1/")); err != nil {
		return HouseholdState{}, err
	}
	if state.SourceRecords, err = hashDomain(tx, strings.TrimPrefix(sourceRecordCollection, "v1/")); err != nil {
		return HouseholdState{}, err
	}
	if state.HouseholdGoals, err = hashDomain(tx, "householdgoal"); err != nil {
		return HouseholdState{}, err
	}
	if state.HouseholdLifeEvents, err = hashDomain(tx, "householdlifeevent"); err != nil {
		return HouseholdState{}, err
	}
	if state.BaselinePlans, err = hashDomain(tx, "baselineplan"); err != nil {
		return HouseholdState{}, err
	}
	if state.TaxYearPositions, err = hashDomain(tx, taxYearPositionCollection); err != nil {
		return HouseholdState{}, err
	}
	if state.PrivateBusinessK1s, err = hashDomain(tx, privateBusinessK1Collection); err != nil {
		return HouseholdState{}, err
	}
	if state.EvidenceRefs, err = hashDomain(tx, strings.TrimPrefix(evidenceRefCollection, "v1/")); err != nil {
		return HouseholdState{}, err
	}
	if state.ExtractionIntakes, err = hashDomain(tx, strings.TrimPrefix(extractionIntakeCollection, "v1/")); err != nil {
		return HouseholdState{}, err
	}
	if state.ClosePolicy, err = hashDomain(tx, closePolicyCollection); err != nil {
		return HouseholdState{}, err
	}
	if state.StandingAuthorizations, err = hashDomain(tx, standingAuthorizationCollection); err != nil {
		return HouseholdState{}, err
	}
	if state.StandingAuthUsages, err = hashDomain(tx, standingAuthUsageCollection); err != nil {
		return HouseholdState{}, err
	}

	state.Digest = computeHouseholdOverallDigest(state)
	return state, nil
}
