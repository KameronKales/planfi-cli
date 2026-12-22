package planning

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/planwire"
	"github.com/KameronKales/planfi-cli/internal/storage"
	"github.com/KameronKales/planfi-cli/quotes"
)

const (
	// Canonical AdapterValidationIssue.Code values returned by
	// ValidateNormalizedBatchOffline.
	AdapterValidationCodeInvalidSource           = "invalid_source"
	AdapterValidationCodeInvalidBatch            = "invalid_batch"
	AdapterValidationCodeSecretMaterialRejected  = "secret_material_rejected"
	AdapterValidationCodeSourceIDMismatch        = "source_id_mismatch"
	AdapterValidationCodeUnboundTarget           = "unbound_target"
	AdapterValidationCodeUnsupportedDomain       = "unsupported_domain"
	AdapterValidationCodeDuplicateExternalID     = "duplicate_external_id_in_batch"
	AdapterValidationCodeInvalidItemPayload      = "invalid_item_payload"
	AdapterValidationCodeArithmeticContradiction = "arithmetic_contradiction"
	AdapterValidationCodeInvalidCoverageUpdate   = "invalid_coverage_update"

	// Canonical AdapterContractCheck.Name values executed deterministically by
	// VerifyAdapterContract.
	AdapterCheckIdempotencyReplay           = "idempotency_replay"
	AdapterCheckOverlappingWindowCoalescing = "overlapping_window_coalescing"
	AdapterCheckOutOfOrderObservations      = "out_of_order_observations"
	AdapterCheckPendingToPostedAndExpiry    = "pending_to_posted_and_expiry"
	AdapterCheckStaleVsNoActivityFreshness  = "stale_vs_no_activity_freshness"
	AdapterCheckMultiSourcePrecedence       = "multi_source_precedence"
	AdapterCheckSecretCredentialRejection   = "secret_credential_rejection"
	AdapterCheckFailClosedConflictRollback  = "fail_closed_conflict_rollback"
)

// AdapterValidationIssue identifies one deterministic payload, binding,
// arithmetic, duplicate-key, or secret-hygiene violation detected offline by
// ValidateNormalizedBatchOffline without opening a household store.
type AdapterValidationIssue struct {
	Code             string           `json:"code"`
	FieldPath        string           `json:"fieldPath,omitempty"`
	ItemType         string           `json:"itemType,omitempty"`
	Domain           DataSourceDomain `json:"domain,omitempty"`
	TargetRef        SourceTargetRef  `json:"targetRef,omitempty"`
	ExternalRecordID string           `json:"externalRecordId,omitempty"`
	Message          string           `json:"message"`
}

// AdapterValidationReport summarizes the pure, zero-DB validation outcome of
// ValidateNormalizedBatchOffline. All issue messages and metadata are sanitized
// so rejected credentials or private key material are never echoed.
type AdapterValidationReport struct {
	Valid          bool                     `json:"valid"`
	SourceID       string                   `json:"sourceId,omitempty"`
	TotalItems     int                      `json:"totalItems"`
	HasCoverage    bool                     `json:"hasCoverage,omitempty"`
	SecretRejected bool                     `json:"secretRejected,omitempty"`
	Issues         []AdapterValidationIssue `json:"issues"`
}

// AdapterIdempotencyScenario supplies a valid normalized batch used to verify
// dryRun zero-mutation, clean initial commit, and idempotent replay with zero
// canonical state drift.
type AdapterIdempotencyScenario struct {
	Batch IngestNormalizedBatchRequest
}

// AdapterCoverageCoalescingScenario supplies disjoint SyncCoverage windows and
// an overlapping backfill window to verify incomplete_history gap detection and
// deterministic coalescing into a single contiguous complete window.
type AdapterCoverageCoalescingScenario struct {
	DisjointWindows       []RecordSyncCoverageRequest
	BackfillWindow        RecordSyncCoverageRequest
	AssessRequest         AssessSourceCoverageRequest
	ExpectedMergedFrom    string
	ExpectedMergedThrough string
}

// AdapterOutOfOrderScenario supplies a newer/posted batch followed by an
// out-of-order stale pending or older dated observation batch whose items must
// all be ignored without mutating canonical ledgers.
type AdapterOutOfOrderScenario struct {
	NewerBatch IngestNormalizedBatchRequest
	StaleBatch IngestNormalizedBatchRequest
}

// AdapterPendingLifecycleScenario supplies a pending batch (segregated from
// settled ledgers) followed by a settlement batch that promotes pending item(s)
// to posted and expires pending hold(s), leaving pendingCount == 0.
type AdapterPendingLifecycleScenario struct {
	PendingBatch    IngestNormalizedBatchRequest
	SettlementBatch IngestNormalizedBatchRequest
	TargetRef       SourceTargetRef
	Domain          DataSourceDomain
	AsOf            string
}

// AdapterFreshnessScenario supplies a verified no_activity coverage update and
// exact boundary evaluation dates proving fresh=true at maxStaleDays and
// stale/fresh=false at maxStaleDays+1 (plus optional partial_failure watermark
// preservation).
type AdapterFreshnessScenario struct {
	NoActivityUpdate     RecordSyncCoverageRequest
	FreshAsOf            string
	StaleAsOf            string
	PartialFailureUpdate *RecordSyncCoverageRequest
}

// AdapterMultiSourceScenario supplies an authoritative batch, a lower-authority
// exact-cent corroborating batch, a lower-authority disagreeing batch (which
// must fail closed with authority_conflict), and an optional duplicate-rank
// DataSource registration attempt.
type AdapterMultiSourceScenario struct {
	AuthoritativeBatch  IngestNormalizedBatchRequest
	CorroboratingBatch  IngestNormalizedBatchRequest
	ConflictingBatch    IngestNormalizedBatchRequest
	DuplicateRankSource *SaveDataSourceRequest
}

// AdapterSecretRejectionScenario supplies a credential-bearing batch (and
// optional credential-bearing DataSource) along with injected secret substrings
// that must never be echoed in any error or validation report.
type AdapterSecretRejectionScenario struct {
	SecretBatch  IngestNormalizedBatchRequest
	SecretTokens []string
	SecretSource *SaveDataSourceRequest
}

// AdapterConflictRollbackScenario supplies optional setup batches and a mixed
// batch containing at least one valid item alongside a conflicting item (and
// optional coverageUpdate) that must roll back atomically with zero mutations.
type AdapterConflictRollbackScenario struct {
	SetupBatches     []IngestNormalizedBatchRequest
	ConflictingBatch IngestNormalizedBatchRequest
}

// AdapterContractFixture supplies deterministic, offline synthetic adapter
// payloads used by VerifyAdapterContract to assert all 8 A1 adapter lifecycle
// invariants against isolated household stores.
type AdapterContractFixture struct {
	// SeedHousehold optionally populates canonical household targets (e.g.,
	// bank postings/accounts, cards, investment accounts, loans, other assets,
	// entities) in each fresh isolated store before registering Sources.
	SeedHousehold func(ctx context.Context, h *Household) error

	// Sources are the active DataSource registrations persisted in each
	// isolated store before running contract scenarios.
	Sources []SaveDataSourceRequest

	IdempotencyReplay           *AdapterIdempotencyScenario
	OverlappingWindowCoalescing *AdapterCoverageCoalescingScenario
	OutOfOrderObservations      *AdapterOutOfOrderScenario
	PendingToPostedAndExpiry    *AdapterPendingLifecycleScenario
	StaleVsNoActivityFreshness  *AdapterFreshnessScenario
	MultiSourcePrecedence       *AdapterMultiSourceScenario
	SecretCredentialRejection   *AdapterSecretRejectionScenario
	FailClosedConflictRollback  *AdapterConflictRollbackScenario
}

// AdapterContractCheck reports the deterministic result of one conformance
// invariant evaluated by VerifyAdapterContract.
type AdapterContractCheck struct {
	Name    string `json:"name"`
	Passed  bool   `json:"passed"`
	Detail  string `json:"detail,omitempty"`
	Failure string `json:"failure,omitempty"`
}

// AdapterContractReport summarizes the deterministic offline execution of all
// 8 A1 adapter contract checks in VerifyAdapterContract.
type AdapterContractReport struct {
	Passed      bool                   `json:"passed"`
	TotalChecks int                    `json:"totalChecks"`
	PassedCount int                    `json:"passedCount"`
	FailedCount int                    `json:"failedCount"`
	Checks      []AdapterContractCheck `json:"checks"`
}

// ValidateNormalizedBatchOffline performs pure, zero-DB, zero-network
// validation of a DataSource definition and an IngestNormalizedBatchRequest.
//
// It checks structural contracts, secret/credential hygiene across all fields,
// sourceId alignment, binding and domain capability resolution, intra-batch
// duplicate externalRecordId keys, brokerage/quote/valuation payload rules,
// exact-cent payroll conservation, and optional coverageUpdate invariants.
//
// Validation findings are returned deterministically in AdapterValidationReport
// with Valid=false and sanitized Issues (never echoing rejected credentials or
// private keys).
func ValidateNormalizedBatchOffline(source DataSource, batch IngestNormalizedBatchRequest) (AdapterValidationReport, error) {
	report := AdapterValidationReport{
		Valid:       true,
		TotalItems:  batch.ItemCount(),
		HasCoverage: batch.CoverageUpdate != nil,
		Issues:      []AdapterValidationIssue{},
	}

	addIssue := func(issue AdapterValidationIssue) {
		if issue.Code == AdapterValidationCodeSecretMaterialRejected {
			report.SecretRejected = true
		}
		if issue.ExternalRecordID != "" && ValidateNoCredentialMaterial("", issue.ExternalRecordID) != nil {
			issue.ExternalRecordID = ""
		}
		if issue.TargetRef != "" && ValidateNoCredentialMaterial("", string(issue.TargetRef)) != nil {
			issue.TargetRef = ""
		}
		report.Issues = append(report.Issues, issue)
		report.Valid = false
	}

	addFromErr := func(prefix, fallbackCode, itemType string, domain DataSourceDomain, targetRef SourceTargetRef, extID string, err error) {
		if err == nil {
			return
		}
		code, ptr, msg, _ := classifyOfflineValidationError(err, fallbackCode)
		addIssue(AdapterValidationIssue{
			Code:             code,
			FieldPath:        joinJSONPointer(prefix, ptr),
			ItemType:         itemType,
			Domain:           domain,
			TargetRef:        targetRef,
			ExternalRecordID: extID,
			Message:          msg,
		})
	}

	// 1. Validate DataSource and its credential hygiene.
	var canonSource DataSource
	var sourceErr error
	if err := ValidateNoCredentialMaterial("id", source.ID); err != nil {
		sourceErr = err
	} else {
		canonSource, sourceErr = source.Canonical()
	}
	sourceValid := sourceErr == nil
	if sourceErr != nil {
		addFromErr("/source", AdapterValidationCodeInvalidSource, "", "", "", "", sourceErr)
	} else {
		report.SourceID = canonSource.ID
	}

	// 2. Validate top-level batch metadata & credential hygiene.
	if err := ValidateNoCredentialMaterial("sourceId", batch.SourceID); err != nil {
		addFromErr("", AdapterValidationCodeSecretMaterialRejected, "", "", "", "", err)
	} else if err := ValidateDataSourceID(batch.SourceID); err != nil {
		addFromErr("", AdapterValidationCodeInvalidBatch, "", "", "", "", contractjson.At("sourceId", err))
	} else {
		if report.SourceID == "" {
			report.SourceID = batch.SourceID
		}
		if sourceValid && batch.SourceID != canonSource.ID {
			addIssue(AdapterValidationIssue{
				Code:      AdapterValidationCodeSourceIDMismatch,
				FieldPath: "/sourceId",
				Message:   fmt.Sprintf("batch sourceId %q does not match data source id %q", batch.SourceID, canonSource.ID),
			})
		}
	}

	if batch.ConflictPolicy != "" && !batch.ConflictPolicy.IsValid() {
		addIssue(AdapterValidationIssue{
			Code:      AdapterValidationCodeInvalidBatch,
			FieldPath: "/conflictPolicy",
			Message:   "conflictPolicy must be fail_closed or authoritative_supersedes",
		})
	}
	if batch.ImportedAt != "" {
		if _, err := storage.ValidateRecordedAt(batch.ImportedAt); err != nil {
			addFromErr("", AdapterValidationCodeInvalidBatch, "", "", "", "", contractjson.At("importedAt", contractjson.Invalid(err)))
		}
	}
	if batch.EffectiveAt != "" {
		if err := validateOtherAssetEffectiveAt(batch.EffectiveAt); err != nil {
			addFromErr("", AdapterValidationCodeInvalidBatch, "", "", "", "", contractjson.At("effectiveAt", err))
		}
	}
	if err := validateProvenanceIDWithHygiene("actorEntityId", batch.ActorEntityID); err != nil {
		addFromErr("", AdapterValidationCodeInvalidBatch, "", "", "", "", err)
	}
	if err := validateProvenanceIDWithHygiene("sourceDocId", batch.SourceDocID); err != nil {
		addFromErr("", AdapterValidationCodeInvalidBatch, "", "", "", "", err)
	}
	if err := validateProvenanceIDWithHygiene("proposalId", batch.ProposalID); err != nil {
		addFromErr("", AdapterValidationCodeInvalidBatch, "", "", "", "", err)
	}

	total := batch.ItemCount()
	if total == 0 && batch.CoverageUpdate == nil {
		addIssue(AdapterValidationIssue{
			Code:    AdapterValidationCodeInvalidBatch,
			Message: "batch must contain at least one normalized item or coverageUpdate",
		})
	}
	if total > IngestNormalizedBatchMaxItems {
		addIssue(AdapterValidationIssue{
			Code:    AdapterValidationCodeInvalidBatch,
			Message: fmt.Sprintf("batch item count %d exceeds maximum of %d items", total, IngestNormalizedBatchMaxItems),
		})
	}

	sourceEnv := VersionedEnvelope[DataSource]{Payload: canonSource}
	seenBatchIDs := make(map[sourceDomainExternalKey]struct{}, total)
	checkDup := func(prefix, itemType string, domain DataSourceDomain, targetRef SourceTargetRef, extID string) {
		key := sourceDomainExternalKey{sourceID: batch.SourceID, domain: domain, externalID: extID}
		if _, dup := seenBatchIDs[key]; dup {
			addIssue(AdapterValidationIssue{
				Code:             AdapterValidationCodeDuplicateExternalID,
				FieldPath:        joinJSONPointer(prefix, "/externalRecordId"),
				ItemType:         itemType,
				Domain:           domain,
				TargetRef:        targetRef,
				ExternalRecordID: extID,
				Message:          "duplicate externalRecordId within the same normalized batch for source and domain",
			})
			return
		}
		seenBatchIDs[key] = struct{}{}
	}

	// 3. Validate all 8 normalized item categories offline.
	for i, item := range batch.BankTransactions {
		prefix := "/bankTransactions/" + strconv.Itoa(i)
		if err := item.Validate(); err != nil {
			addFromErr(prefix, AdapterValidationCodeInvalidItemPayload, IngestItemTypeBankTransaction, DataSourceDomainTransactions, item.TargetRef, item.ExternalRecordID, err)
			continue
		}
		if sourceValid {
			auth, err := resolveBindingAuthorityFromSource(sourceEnv, DataSourceDomainTransactions, item.TargetRef)
			if err != nil {
				addFromErr(prefix, classifyBindingErrorCode(err), IngestItemTypeBankTransaction, DataSourceDomainTransactions, item.TargetRef, item.ExternalRecordID, err)
				continue
			}
			checkDup(prefix, IngestItemTypeBankTransaction, DataSourceDomainTransactions, auth.TargetRef, item.ExternalRecordID)
		} else {
			checkDup(prefix, IngestItemTypeBankTransaction, DataSourceDomainTransactions, item.TargetRef, item.ExternalRecordID)
		}
	}

	for i, item := range batch.BankBalances {
		prefix := "/bankBalances/" + strconv.Itoa(i)
		if err := item.Validate(); err != nil {
			addFromErr(prefix, AdapterValidationCodeInvalidItemPayload, IngestItemTypeBankBalance, DataSourceDomainBalances, item.TargetRef, item.ExternalRecordID, err)
			continue
		}
		if sourceValid {
			auth, err := resolveBindingAuthorityFromSource(sourceEnv, DataSourceDomainBalances, item.TargetRef)
			if err != nil {
				addFromErr(prefix, classifyBindingErrorCode(err), IngestItemTypeBankBalance, DataSourceDomainBalances, item.TargetRef, item.ExternalRecordID, err)
				continue
			}
			checkDup(prefix, IngestItemTypeBankBalance, DataSourceDomainBalances, auth.TargetRef, item.ExternalRecordID)
		} else {
			checkDup(prefix, IngestItemTypeBankBalance, DataSourceDomainBalances, item.TargetRef, item.ExternalRecordID)
		}
	}

	for i, item := range batch.CardStatements {
		prefix := "/cardStatements/" + strconv.Itoa(i)
		if err := item.Validate(); err != nil {
			addFromErr(prefix, AdapterValidationCodeInvalidItemPayload, IngestItemTypeCardStatement, DataSourceDomainStatements, item.TargetRef, item.ExternalRecordID, err)
			continue
		}
		if sourceValid {
			auth, err := resolveBindingAuthorityFromSource(sourceEnv, DataSourceDomainStatements, item.TargetRef)
			if err != nil {
				addFromErr(prefix, classifyBindingErrorCode(err), IngestItemTypeCardStatement, DataSourceDomainStatements, item.TargetRef, item.ExternalRecordID, err)
				continue
			}
			checkDup(prefix, IngestItemTypeCardStatement, DataSourceDomainStatements, auth.TargetRef, item.ExternalRecordID)
		} else {
			checkDup(prefix, IngestItemTypeCardStatement, DataSourceDomainStatements, item.TargetRef, item.ExternalRecordID)
		}
	}

	for i, item := range batch.BrokerageActivities {
		prefix := "/brokerageActivities/" + strconv.Itoa(i)
		if err := item.Validate(); err != nil {
			addFromErr(prefix, AdapterValidationCodeInvalidItemPayload, IngestItemTypeBrokerageActivity, DataSourceDomainTransactions, item.TargetRef, item.ExternalRecordID, err)
			continue
		}
		if _, err := prepareNormalizedBrokerageActivity(item); err != nil {
			addFromErr(prefix, AdapterValidationCodeInvalidItemPayload, IngestItemTypeBrokerageActivity, DataSourceDomainTransactions, item.TargetRef, item.ExternalRecordID, err)
			continue
		}
		if sourceValid {
			auth, err := resolveBrokerageActivityAuthority(sourceEnv, item)
			if err != nil {
				addFromErr(prefix, classifyBindingErrorCode(err), IngestItemTypeBrokerageActivity, DataSourceDomainTransactions, item.TargetRef, item.ExternalRecordID, err)
				continue
			}
			checkDup(prefix, IngestItemTypeBrokerageActivity, auth.Domain, auth.TargetRef, item.ExternalRecordID)
		} else {
			checkDup(prefix, IngestItemTypeBrokerageActivity, DataSourceDomainTransactions, item.TargetRef, item.ExternalRecordID)
		}
	}

	for i, item := range batch.AccountValuations {
		prefix := "/accountValuations/" + strconv.Itoa(i)
		if err := item.Validate(); err != nil {
			addFromErr(prefix, AdapterValidationCodeInvalidItemPayload, IngestItemTypeAccountValuation, DataSourceDomainBalances, item.TargetRef, item.ExternalRecordID, err)
			continue
		}
		canonRef, err := ParseSourceTargetRef(string(item.TargetRef))
		if err != nil {
			addFromErr(prefix, AdapterValidationCodeInvalidItemPayload, IngestItemTypeAccountValuation, DataSourceDomainBalances, item.TargetRef, item.ExternalRecordID, contractjson.At("targetRef", err))
			continue
		}
		targetKind, _, err := canonRef.Split()
		if err != nil {
			addFromErr(prefix, AdapterValidationCodeInvalidItemPayload, IngestItemTypeAccountValuation, DataSourceDomainBalances, item.TargetRef, item.ExternalRecordID, contractjson.At("targetRef", err))
			continue
		}
		if targetKind == SourceTargetOther {
			if len(item.Holdings) > 0 {
				addIssue(AdapterValidationIssue{
					Code:             AdapterValidationCodeInvalidItemPayload,
					FieldPath:        joinJSONPointer(prefix, "/holdings"),
					ItemType:         IngestItemTypeAccountValuation,
					Domain:           DataSourceDomainBalances,
					TargetRef:        canonRef,
					ExternalRecordID: item.ExternalRecordID,
					Message:          "holdings are not supported for other:* asset valuations",
				})
				continue
			}
			if item.Balance.Cents() > OtherAssetMaxAmountCents {
				addIssue(AdapterValidationIssue{
					Code:             AdapterValidationCodeInvalidItemPayload,
					FieldPath:        joinJSONPointer(prefix, "/balance"),
					ItemType:         IngestItemTypeAccountValuation,
					Domain:           DataSourceDomainBalances,
					TargetRef:        canonRef,
					ExternalRecordID: item.ExternalRecordID,
					Message:          "balance exceeds maximum supported other-asset valuation of $1,000,000,000.00",
				})
				continue
			}
		}
		if sourceValid {
			auth, err := resolveAccountValuationAuthority(sourceEnv, targetKind, item)
			if err != nil {
				addFromErr(prefix, classifyBindingErrorCode(err), IngestItemTypeAccountValuation, DataSourceDomainBalances, canonRef, item.ExternalRecordID, err)
				continue
			}
			checkDup(prefix, IngestItemTypeAccountValuation, auth.Domain, auth.TargetRef, item.ExternalRecordID)
		} else {
			checkDup(prefix, IngestItemTypeAccountValuation, DataSourceDomainBalances, canonRef, item.ExternalRecordID)
		}
	}

	for i, item := range batch.Quotes {
		prefix := "/quotes/" + strconv.Itoa(i)
		if err := item.Validate(); err != nil {
			addFromErr(prefix, AdapterValidationCodeInvalidItemPayload, IngestItemTypeQuote, DataSourceDomainPrices, "", item.ExternalRecordID, err)
			continue
		}
		symbol, err := quotes.NormalizeSymbol(item.Symbol)
		if err != nil {
			addFromErr(prefix, AdapterValidationCodeInvalidItemPayload, IngestItemTypeQuote, DataSourceDomainPrices, "", item.ExternalRecordID, contractjson.At("symbol", err))
			continue
		}
		priceFloat, err := planwire.ExactNumber(item.Price.String())
		if err != nil || priceFloat <= 0 {
			addFromErr(prefix, AdapterValidationCodeInvalidItemPayload, IngestItemTypeQuote, DataSourceDomainPrices, "", item.ExternalRecordID, contractjson.At("price", errors.New("supply a positive USD price within engine precision")))
			continue
		}
		asOfTime, err := storage.ValidateRecordedAt(item.AsOf)
		if err != nil {
			addFromErr(prefix, AdapterValidationCodeInvalidItemPayload, IngestItemTypeQuote, DataSourceDomainPrices, "", item.ExternalRecordID, contractjson.At("asOf", contractjson.Invalid(err)))
			continue
		}
		quoteSource := batch.SourceID
		if quoteSource == "" {
			quoteSource = "offline-adapter"
		}
		if _, err := quotes.Validate(quotes.Quote{
			Symbol: symbol,
			Price:  priceFloat,
			AsOf:   asOfTime.UTC(),
			Source: quoteSource,
		}); err != nil {
			addFromErr(prefix, AdapterValidationCodeInvalidItemPayload, IngestItemTypeQuote, DataSourceDomainPrices, "", item.ExternalRecordID, err)
			continue
		}
		if sourceValid {
			if _, err := resolveBindingAuthorityFromSource(sourceEnv, DataSourceDomainPrices, ""); err != nil {
				addFromErr(prefix, classifyBindingErrorCode(err), IngestItemTypeQuote, DataSourceDomainPrices, "", item.ExternalRecordID, err)
				continue
			}
		}
		checkDup(prefix, IngestItemTypeQuote, DataSourceDomainPrices, "", item.ExternalRecordID)
	}

	for i, item := range batch.LiabilityBalances {
		prefix := "/liabilityBalances/" + strconv.Itoa(i)
		if err := item.Validate(); err != nil {
			addFromErr(prefix, AdapterValidationCodeInvalidItemPayload, IngestItemTypeLiabilityBalance, DataSourceDomainLiabilities, item.TargetRef, item.ExternalRecordID, err)
			continue
		}
		if sourceValid {
			auth, err := resolveBindingAuthorityFromSource(sourceEnv, DataSourceDomainLiabilities, item.TargetRef)
			if err != nil {
				addFromErr(prefix, classifyBindingErrorCode(err), IngestItemTypeLiabilityBalance, DataSourceDomainLiabilities, item.TargetRef, item.ExternalRecordID, err)
				continue
			}
			checkDup(prefix, IngestItemTypeLiabilityBalance, DataSourceDomainLiabilities, auth.TargetRef, item.ExternalRecordID)
		} else {
			checkDup(prefix, IngestItemTypeLiabilityBalance, DataSourceDomainLiabilities, item.TargetRef, item.ExternalRecordID)
		}
	}

	for i, item := range batch.PayrollObservations {
		prefix := "/payrollObservations/" + strconv.Itoa(i)
		if err := item.Validate(); err != nil {
			addFromErr(prefix, AdapterValidationCodeInvalidItemPayload, IngestItemTypePayrollObservation, DataSourceDomainPayroll, item.TargetRef, item.ExternalRecordID, err)
			continue
		}
		if err := validatePayrollConservationOffline(item); err != nil {
			addFromErr(prefix, AdapterValidationCodeArithmeticContradiction, IngestItemTypePayrollObservation, DataSourceDomainPayroll, item.TargetRef, item.ExternalRecordID, err)
			continue
		}
		if sourceValid {
			auth, err := resolveBindingAuthorityFromSource(sourceEnv, DataSourceDomainPayroll, item.TargetRef)
			if err != nil {
				addFromErr(prefix, classifyBindingErrorCode(err), IngestItemTypePayrollObservation, DataSourceDomainPayroll, item.TargetRef, item.ExternalRecordID, err)
				continue
			}
			checkDup(prefix, IngestItemTypePayrollObservation, DataSourceDomainPayroll, auth.TargetRef, item.ExternalRecordID)
		} else {
			checkDup(prefix, IngestItemTypePayrollObservation, DataSourceDomainPayroll, item.TargetRef, item.ExternalRecordID)
		}
	}

	// 4. Validate optional atomic coverageUpdate.
	if batch.CoverageUpdate != nil {
		cov := *batch.CoverageUpdate
		if err := cov.Validate(); err != nil {
			addFromErr("/coverageUpdate", AdapterValidationCodeInvalidCoverageUpdate, "", cov.Domain, cov.TargetRef, "", err)
		} else if err := validateRecordSyncCoverageAllowBackfill(cov); err != nil {
			addFromErr("/coverageUpdate", AdapterValidationCodeInvalidCoverageUpdate, "", cov.Domain, cov.TargetRef, "", err)
		} else {
			if batch.SourceID != "" && cov.SourceID != batch.SourceID {
				addIssue(AdapterValidationIssue{
					Code:      AdapterValidationCodeSourceIDMismatch,
					FieldPath: "/coverageUpdate/sourceId",
					Domain:    cov.Domain,
					TargetRef: cov.TargetRef,
					Message:   fmt.Sprintf("coverageUpdate.sourceId %q must match batch sourceId %q", cov.SourceID, batch.SourceID),
				})
			}
			if sourceValid && cov.Status != SyncCoverageStatusUnsupported {
				if !slices.Contains(canonSource.SupportedDomains, cov.Domain) {
					addIssue(AdapterValidationIssue{
						Code:      AdapterValidationCodeUnsupportedDomain,
						FieldPath: "/coverageUpdate/domain",
						Domain:    cov.Domain,
						TargetRef: cov.TargetRef,
						Message:   fmt.Sprintf("data source %q does not support domain %q", canonSource.ID, cov.Domain),
					})
				} else if !cov.TargetRef.IsEmpty() {
					if _, err := resolveBindingAuthorityFromSource(sourceEnv, cov.Domain, cov.TargetRef); err != nil {
						addFromErr("/coverageUpdate", classifyBindingErrorCode(err), "", cov.Domain, cov.TargetRef, "", err)
					}
				}
			}
		}
	}

	return report, nil
}

// VerifyAdapterContract executes a deterministic, 100% offline A1 adapter
// conformance suite against fresh isolated household stores supplied by
// newStore (e.g., memory.New).
//
// It evaluates all 8 required invariants in canonical order:
//  1. idempotency_replay
//  2. overlapping_window_coalescing
//  3. out_of_order_observations
//  4. pending_to_posted_and_expiry
//  5. stale_vs_no_activity_freshness
//  6. multi_source_precedence
//  7. secret_credential_rejection
//  8. fail_closed_conflict_rollback
//
// Every scenario runs on a freshly opened isolated store so state never leaks
// across checks. Infrastructure errors (nil context, canceled context, nil
// newStore, or nil store returned by newStore) return a non-nil error; contract
// violations and missing scenario fixtures fail closed in AdapterContractReport
// with Passed=false and structured per-check Failure diagnostics.
func VerifyAdapterContract(ctx context.Context, newStore func() household.Store, fixture AdapterContractFixture) (AdapterContractReport, error) {
	if ctx == nil {
		return AdapterContractReport{}, contractjson.Invalid(errors.New("context is required"))
	}
	if err := ctx.Err(); err != nil {
		return AdapterContractReport{}, err
	}
	if newStore == nil {
		return AdapterContractReport{}, contractjson.At("newStore", errors.New("store factory is required"))
	}

	type checkRunner struct {
		name string
		run  func(ctx context.Context, h *Household, sourceByID map[string]DataSource, fixture AdapterContractFixture) (string, error)
	}

	runners := []checkRunner{
		{name: AdapterCheckIdempotencyReplay, run: runAdapterCheckIdempotencyReplay},
		{name: AdapterCheckOverlappingWindowCoalescing, run: runAdapterCheckOverlappingWindowCoalescing},
		{name: AdapterCheckOutOfOrderObservations, run: runAdapterCheckOutOfOrderObservations},
		{name: AdapterCheckPendingToPostedAndExpiry, run: runAdapterCheckPendingToPostedAndExpiry},
		{name: AdapterCheckStaleVsNoActivityFreshness, run: runAdapterCheckStaleVsNoActivityFreshness},
		{name: AdapterCheckMultiSourcePrecedence, run: runAdapterCheckMultiSourcePrecedence},
		{name: AdapterCheckSecretCredentialRejection, run: runAdapterCheckSecretCredentialRejection},
		{name: AdapterCheckFailClosedConflictRollback, run: runAdapterCheckFailClosedConflictRollback},
	}

	report := AdapterContractReport{
		Passed:      true,
		TotalChecks: len(runners),
		Checks:      make([]AdapterContractCheck, 0, len(runners)),
	}

	for _, runner := range runners {
		if err := ctx.Err(); err != nil {
			return AdapterContractReport{}, err
		}
		store := newStore()
		if store == nil {
			return AdapterContractReport{}, contractjson.At("newStore", errors.New("store factory returned nil store"))
		}
		h, err := WithStore(store)
		if err != nil {
			_ = store.Close()
			return AdapterContractReport{}, err
		}

		check := AdapterContractCheck{Name: runner.name}
		sourceByID, setupErr := setupAdapterContractStore(ctx, h, fixture)
		if setupErr != nil {
			check.Passed = false
			check.Failure = fmt.Sprintf("fixture setup failed: %v", setupErr)
		} else {
			detail, checkErr := runner.run(ctx, h, sourceByID, fixture)
			if checkErr != nil {
				check.Passed = false
				check.Failure = checkErr.Error()
			} else {
				check.Passed = true
				check.Detail = detail
			}
		}

		if closeErr := h.Close(); closeErr != nil && check.Passed {
			check.Passed = false
			check.Failure = fmt.Sprintf("close isolated store: %v", closeErr)
		}

		if check.Passed {
			report.PassedCount++
		} else {
			report.FailedCount++
			report.Passed = false
		}
		report.Checks = append(report.Checks, check)
	}

	return report, nil
}

func setupAdapterContractStore(ctx context.Context, h *Household, fixture AdapterContractFixture) (map[string]DataSource, error) {
	if fixture.SeedHousehold != nil {
		if err := fixture.SeedHousehold(ctx, h); err != nil {
			return nil, fmt.Errorf("seed household: %w", err)
		}
	}
	if len(fixture.Sources) == 0 {
		return nil, errors.New("fixture must provide at least one SaveDataSourceRequest in Sources")
	}
	sourceByID := make(map[string]DataSource, len(fixture.Sources))
	for i, req := range fixture.Sources {
		env, err := h.SaveDataSource(ctx, req)
		if err != nil {
			return nil, fmt.Errorf("save fixture source[%d] (%q): %w", i, req.Payload.ID, err)
		}
		sourceByID[env.Payload.ID] = env.Payload
	}
	return sourceByID, nil
}

func runAdapterCheckIdempotencyReplay(ctx context.Context, h *Household, sourceByID map[string]DataSource, fixture AdapterContractFixture) (string, error) {
	sc := fixture.IdempotencyReplay
	if sc == nil {
		return "", errors.New("IdempotencyReplay scenario is required")
	}
	ds, ok := sourceByID[sc.Batch.SourceID]
	if !ok {
		return "", fmt.Errorf("IdempotencyReplay batch sourceId %q is not registered in fixture.Sources", sc.Batch.SourceID)
	}
	if sc.Batch.ItemCount() == 0 {
		return "", errors.New("IdempotencyReplay batch must contain at least one normalized item")
	}

	offlineReport, err := ValidateNormalizedBatchOffline(ds, sc.Batch)
	if err != nil {
		return "", fmt.Errorf("offline validation error: %w", err)
	}
	if !offlineReport.Valid {
		return "", fmt.Errorf("offline validation failed with %d issue(s): %s", len(offlineReport.Issues), firstValidationIssueSummary(offlineReport))
	}

	stateBefore, err := h.StateSummary(ctx)
	if err != nil {
		return "", fmt.Errorf("read initial household state: %w", err)
	}

	dryReq := sc.Batch
	dryReq.DryRun = true
	dryRes, err := h.IngestNormalizedBatch(ctx, dryReq)
	if err != nil {
		return "", fmt.Errorf("dryRun ingest failed: %w", err)
	}
	if !dryRes.Ready || dryRes.Applied || dryRes.AppliedCount != 0 || dryRes.ConflictCount != 0 {
		return "", fmt.Errorf("dryRun expected ready=true applied=false appliedCount=0 conflictCount=0, got ready=%v applied=%v appliedCount=%d conflictCount=%d",
			dryRes.Ready, dryRes.Applied, dryRes.AppliedCount, dryRes.ConflictCount)
	}
	stateAfterDry, err := h.StateSummary(ctx)
	if err != nil {
		return "", fmt.Errorf("read post-dryRun household state: %w", err)
	}
	if stateAfterDry.Digest != stateBefore.Digest {
		return "", errors.New("dryRun mutated household state digest")
	}

	commitReq := sc.Batch
	commitReq.DryRun = false
	firstRes, err := h.IngestNormalizedBatch(ctx, commitReq)
	if err != nil {
		return "", fmt.Errorf("initial commit failed: %w", err)
	}
	if !firstRes.Ready || !firstRes.Applied || firstRes.ConflictCount != 0 {
		return "", fmt.Errorf("initial commit expected ready=true applied=true conflictCount=0, got ready=%v applied=%v conflictCount=%d",
			firstRes.Ready, firstRes.Applied, firstRes.ConflictCount)
	}
	stateAfterCommit, err := h.StateSummary(ctx)
	if err != nil {
		return "", fmt.Errorf("read post-commit household state: %w", err)
	}
	if stateAfterCommit.Digest == stateBefore.Digest {
		return "", errors.New("initial commit did not persist any household state change")
	}

	replayRes, err := h.IngestNormalizedBatch(ctx, commitReq)
	if err != nil {
		return "", fmt.Errorf("replay commit failed: %w", err)
	}
	if !replayRes.Ready || !replayRes.Applied || replayRes.ConflictCount != 0 {
		return "", fmt.Errorf("replay expected ready=true applied=true conflictCount=0, got ready=%v applied=%v conflictCount=%d",
			replayRes.Ready, replayRes.Applied, replayRes.ConflictCount)
	}
	if replayRes.DuplicateCount != commitReq.ItemCount() || replayRes.AppliedCount != 0 || replayRes.PendingCount != 0 || replayRes.PromotedCount != 0 {
		return "", fmt.Errorf("replay expected duplicateCount=%d and zero new writes, got duplicateCount=%d appliedCount=%d pendingCount=%d promotedCount=%d",
			commitReq.ItemCount(), replayRes.DuplicateCount, replayRes.AppliedCount, replayRes.PendingCount, replayRes.PromotedCount)
	}

	stateAfterReplay, err := h.StateSummary(ctx)
	if err != nil {
		return "", fmt.Errorf("read post-replay household state: %w", err)
	}
	if commitReq.CoverageUpdate == nil {
		if stateAfterReplay.Digest != stateAfterCommit.Digest {
			return "", errors.New("idempotent replay mutated household state digest")
		}
	} else if !canonicalLedgersMatch(stateAfterCommit, stateAfterReplay) || stateAfterReplay.SourceRecords.Digest != stateAfterCommit.SourceRecords.Digest {
		return "", errors.New("idempotent replay mutated canonical ledgers or source records")
	}

	if err := verifyHouseholdIntegrity(ctx, h); err != nil {
		return "", err
	}
	return fmt.Sprintf("dryRun wrote 0 bytes; committed %d item(s) and replayed %d duplicate(s) with zero drift",
		firstRes.TotalItems, replayRes.DuplicateCount), nil
}

func runAdapterCheckOverlappingWindowCoalescing(ctx context.Context, h *Household, _ map[string]DataSource, fixture AdapterContractFixture) (string, error) {
	sc := fixture.OverlappingWindowCoalescing
	if sc == nil {
		return "", errors.New("OverlappingWindowCoalescing scenario is required")
	}
	if len(sc.DisjointWindows) < 2 {
		return "", errors.New("OverlappingWindowCoalescing requires at least 2 disjoint coverage windows")
	}

	for i, w := range sc.DisjointWindows {
		if _, err := h.RecordSyncCoverage(ctx, w); err != nil {
			return "", fmt.Errorf("record disjoint window[%d]: %w", i, err)
		}
	}

	beforeAssess, err := h.AssessSourceCoverage(ctx, sc.AssessRequest)
	if err != nil {
		return "", fmt.Errorf("assess disjoint coverage: %w", err)
	}
	beforeCov, found := findSourceDomainCoverage(beforeAssess.Sources, sc.BackfillWindow.SourceID, sc.BackfillWindow.Domain, sc.BackfillWindow.TargetRef)
	if !found {
		return "", fmt.Errorf("assess disjoint coverage did not return tuple (%s, %s, %s)",
			sc.BackfillWindow.SourceID, sc.BackfillWindow.Domain, sc.BackfillWindow.TargetRef)
	}
	if beforeCov.EffectiveStatus != EffectiveCoverageIncompleteHistory || len(beforeCov.Gaps) == 0 || beforeCov.Ready {
		return "", fmt.Errorf("disjoint windows expected effectiveStatus=incomplete_history with gaps>0 and ready=false, got status=%s gaps=%d ready=%v",
			beforeCov.EffectiveStatus, len(beforeCov.Gaps), beforeCov.Ready)
	}
	if len(beforeCov.CoveredWindows) < 2 {
		return "", fmt.Errorf("disjoint windows expected >=2 distinct coveredWindows before backfill, got %d", len(beforeCov.CoveredWindows))
	}

	if _, err := h.RecordSyncCoverage(ctx, sc.BackfillWindow); err != nil {
		return "", fmt.Errorf("record overlapping backfill window: %w", err)
	}

	afterAssess, err := h.AssessSourceCoverage(ctx, sc.AssessRequest)
	if err != nil {
		return "", fmt.Errorf("assess coalesced coverage: %w", err)
	}
	afterCov, found := findSourceDomainCoverage(afterAssess.Sources, sc.BackfillWindow.SourceID, sc.BackfillWindow.Domain, sc.BackfillWindow.TargetRef)
	if !found {
		return "", fmt.Errorf("assess coalesced coverage did not return tuple (%s, %s, %s)",
			sc.BackfillWindow.SourceID, sc.BackfillWindow.Domain, sc.BackfillWindow.TargetRef)
	}
	if len(afterCov.Gaps) != 0 || len(afterCov.CoveredWindows) != 1 || !afterCov.Ready || !afterCov.Fresh || afterCov.EffectiveStatus != EffectiveCoverageComplete {
		return "", fmt.Errorf("overlapping backfill expected complete single window with 0 gaps and ready=true, got status=%s windows=%d gaps=%d ready=%v fresh=%v",
			afterCov.EffectiveStatus, len(afterCov.CoveredWindows), len(afterCov.Gaps), afterCov.Ready, afterCov.Fresh)
	}
	if sc.ExpectedMergedFrom != "" && afterCov.CoveredFrom != sc.ExpectedMergedFrom {
		return "", fmt.Errorf("coalesced coveredFrom = %q, want %q", afterCov.CoveredFrom, sc.ExpectedMergedFrom)
	}
	if sc.ExpectedMergedThrough != "" && afterCov.CoveredThrough != sc.ExpectedMergedThrough {
		return "", fmt.Errorf("coalesced coveredThrough = %q, want %q", afterCov.CoveredThrough, sc.ExpectedMergedThrough)
	}

	if err := verifyHouseholdIntegrity(ctx, h); err != nil {
		return "", err
	}
	return fmt.Sprintf("detected %d gap(s) across %d disjoint windows, then coalesced into [%s..%s] with 0 gaps",
		len(beforeCov.Gaps), len(beforeCov.CoveredWindows), afterCov.CoveredFrom, afterCov.CoveredThrough), nil
}

func runAdapterCheckOutOfOrderObservations(ctx context.Context, h *Household, sourceByID map[string]DataSource, fixture AdapterContractFixture) (string, error) {
	sc := fixture.OutOfOrderObservations
	if sc == nil {
		return "", errors.New("OutOfOrderObservations scenario is required")
	}
	if sc.NewerBatch.ItemCount() == 0 || sc.StaleBatch.ItemCount() == 0 {
		return "", errors.New("OutOfOrderObservations requires non-empty NewerBatch and StaleBatch")
	}
	for label, batch := range map[string]IngestNormalizedBatchRequest{"NewerBatch": sc.NewerBatch, "StaleBatch": sc.StaleBatch} {
		ds, ok := sourceByID[batch.SourceID]
		if !ok {
			return "", fmt.Errorf("%s sourceId %q is not registered in fixture.Sources", label, batch.SourceID)
		}
		rep, err := ValidateNormalizedBatchOffline(ds, batch)
		if err != nil {
			return "", fmt.Errorf("offline validate %s: %w", label, err)
		}
		if !rep.Valid {
			return "", fmt.Errorf("offline validate %s failed: %s", label, firstValidationIssueSummary(rep))
		}
	}

	newerReq := sc.NewerBatch
	newerReq.DryRun = false
	newerRes, err := h.IngestNormalizedBatch(ctx, newerReq)
	if err != nil {
		return "", fmt.Errorf("commit NewerBatch: %w", err)
	}
	if !newerRes.Ready || !newerRes.Applied || newerRes.ConflictCount != 0 {
		return "", fmt.Errorf("NewerBatch expected ready=true applied=true conflictCount=0, got ready=%v applied=%v conflictCount=%d",
			newerRes.Ready, newerRes.Applied, newerRes.ConflictCount)
	}

	stateAfterNewer, err := h.StateSummary(ctx)
	if err != nil {
		return "", fmt.Errorf("read post-NewerBatch state: %w", err)
	}

	staleReq := sc.StaleBatch
	staleReq.DryRun = false
	staleRes, err := h.IngestNormalizedBatch(ctx, staleReq)
	if err != nil {
		return "", fmt.Errorf("commit StaleBatch: %w", err)
	}
	if !staleRes.Ready || !staleRes.Applied || staleRes.ConflictCount != 0 {
		return "", fmt.Errorf("StaleBatch expected ready=true applied=true conflictCount=0, got ready=%v applied=%v conflictCount=%d",
			staleRes.Ready, staleRes.Applied, staleRes.ConflictCount)
	}
	if staleRes.IgnoredStaleCount != staleReq.ItemCount() || staleRes.AppliedCount != 0 || staleRes.PendingCount != 0 || staleRes.PromotedCount != 0 {
		return "", fmt.Errorf("StaleBatch expected ignoredStaleCount=%d and zero writes, got ignoredStaleCount=%d appliedCount=%d pendingCount=%d promotedCount=%d",
			staleReq.ItemCount(), staleRes.IgnoredStaleCount, staleRes.AppliedCount, staleRes.PendingCount, staleRes.PromotedCount)
	}
	for _, item := range staleRes.Items {
		if item.Status != IngestItemStatusIgnoredStalePending && item.Status != IngestItemStatusIgnoredStaleObservation {
			return "", fmt.Errorf("stale item %q produced status %q, want ignored_stale_pending or ignored_stale_observation",
				item.ExternalRecordID, item.Status)
		}
	}

	stateAfterStale, err := h.StateSummary(ctx)
	if err != nil {
		return "", fmt.Errorf("read post-StaleBatch state: %w", err)
	}
	if !canonicalLedgersMatch(stateAfterNewer, stateAfterStale) {
		return "", errors.New("out-of-order stale batch mutated canonical ledgers")
	}

	if err := verifyHouseholdIntegrity(ctx, h); err != nil {
		return "", err
	}
	return fmt.Sprintf("committed %d newer item(s) and ignored %d out-of-order stale item(s) with zero canonical regression",
		newerRes.TotalItems, staleRes.IgnoredStaleCount), nil
}

func runAdapterCheckPendingToPostedAndExpiry(ctx context.Context, h *Household, sourceByID map[string]DataSource, fixture AdapterContractFixture) (string, error) {
	sc := fixture.PendingToPostedAndExpiry
	if sc == nil {
		return "", errors.New("PendingToPostedAndExpiry scenario is required")
	}
	if sc.PendingBatch.ItemCount() == 0 || sc.SettlementBatch.ItemCount() == 0 {
		return "", errors.New("PendingToPostedAndExpiry requires non-empty PendingBatch and SettlementBatch")
	}
	if sc.TargetRef.IsEmpty() || !sc.Domain.IsValid() || sc.AsOf == "" {
		return "", errors.New("PendingToPostedAndExpiry requires TargetRef, Domain, and AsOf")
	}
	for label, batch := range map[string]IngestNormalizedBatchRequest{"PendingBatch": sc.PendingBatch, "SettlementBatch": sc.SettlementBatch} {
		ds, ok := sourceByID[batch.SourceID]
		if !ok {
			return "", fmt.Errorf("%s sourceId %q is not registered in fixture.Sources", label, batch.SourceID)
		}
		rep, err := ValidateNormalizedBatchOffline(ds, batch)
		if err != nil {
			return "", fmt.Errorf("offline validate %s: %w", label, err)
		}
		if !rep.Valid {
			return "", fmt.Errorf("offline validate %s failed: %s", label, firstValidationIssueSummary(rep))
		}
	}

	stateBefore, err := h.StateSummary(ctx)
	if err != nil {
		return "", fmt.Errorf("read pre-pending state: %w", err)
	}

	pendReq := sc.PendingBatch
	pendReq.DryRun = false
	pendRes, err := h.IngestNormalizedBatch(ctx, pendReq)
	if err != nil {
		return "", fmt.Errorf("commit PendingBatch: %w", err)
	}
	if !pendRes.Ready || !pendRes.Applied || pendRes.ConflictCount != 0 || pendRes.PendingCount == 0 || pendRes.AppliedCount != 0 || pendRes.PromotedCount != 0 {
		return "", fmt.Errorf("PendingBatch expected ready=true applied=true pendingCount>0 appliedCount=0 promotedCount=0, got ready=%v applied=%v pending=%d appliedCount=%d promoted=%d conflicts=%d",
			pendRes.Ready, pendRes.Applied, pendRes.PendingCount, pendRes.AppliedCount, pendRes.PromotedCount, pendRes.ConflictCount)
	}

	stateAfterPending, err := h.StateSummary(ctx)
	if err != nil {
		return "", fmt.Errorf("read post-pending state: %w", err)
	}
	if !canonicalLedgersMatch(stateBefore, stateAfterPending) {
		return "", errors.New("pending observations mutated settled canonical ledgers")
	}
	if stateAfterPending.SourceRecords.Count <= stateBefore.SourceRecords.Count {
		return "", errors.New("pending observations did not persist SourceRecord tracking entries")
	}

	assessPending, err := h.AssessSourceCoverage(ctx, AssessSourceCoverageRequest{
		AsOf:       sc.AsOf,
		TargetRefs: []SourceTargetRef{sc.TargetRef},
		Domains:    []DataSourceDomain{sc.Domain},
	})
	if err != nil {
		return "", fmt.Errorf("assess coverage while pending: %w", err)
	}
	pendingSummary, found := findTargetCoverageSummary(assessPending.Targets, sc.TargetRef, sc.Domain)
	if !found || pendingSummary.PendingCount < pendRes.PendingCount {
		return "", fmt.Errorf("expected AssessSourceCoverage pendingCount >= %d for (%s, %s), got found=%v pendingCount=%d",
			pendRes.PendingCount, sc.TargetRef, sc.Domain, found, pendingSummary.PendingCount)
	}

	settleReq := sc.SettlementBatch
	settleReq.DryRun = false
	settleRes, err := h.IngestNormalizedBatch(ctx, settleReq)
	if err != nil {
		return "", fmt.Errorf("commit SettlementBatch: %w", err)
	}
	if !settleRes.Ready || !settleRes.Applied || settleRes.ConflictCount != 0 || settleRes.PromotedCount == 0 || settleRes.ExpiredCount == 0 {
		return "", fmt.Errorf("SettlementBatch expected ready=true applied=true promotedCount>=1 expiredCount>=1 conflictCount=0, got ready=%v applied=%v promoted=%d expired=%d conflicts=%d",
			settleRes.Ready, settleRes.Applied, settleRes.PromotedCount, settleRes.ExpiredCount, settleRes.ConflictCount)
	}

	stateAfterSettle, err := h.StateSummary(ctx)
	if err != nil {
		return "", fmt.Errorf("read post-settlement state: %w", err)
	}
	if canonicalLedgersMatch(stateBefore, stateAfterSettle) {
		return "", errors.New("pending-to-posted promotion did not settle any canonical ledger record")
	}

	assessSettled, err := h.AssessSourceCoverage(ctx, AssessSourceCoverageRequest{
		AsOf:       sc.AsOf,
		TargetRefs: []SourceTargetRef{sc.TargetRef},
		Domains:    []DataSourceDomain{sc.Domain},
	})
	if err != nil {
		return "", fmt.Errorf("assess coverage after settlement: %w", err)
	}
	settledSummary, found := findTargetCoverageSummary(assessSettled.Targets, sc.TargetRef, sc.Domain)
	if !found || settledSummary.PendingCount != 0 {
		return "", fmt.Errorf("expected pendingCount=0 after promotion and hold expiry, got found=%v pendingCount=%d",
			found, settledSummary.PendingCount)
	}

	if err := verifyHouseholdIntegrity(ctx, h); err != nil {
		return "", err
	}
	return fmt.Sprintf("segregated %d pending item(s), promoted %d to posted, and expired %d hold(s) leaving pendingCount=0",
		pendRes.PendingCount, settleRes.PromotedCount, settleRes.ExpiredCount), nil
}

func runAdapterCheckStaleVsNoActivityFreshness(ctx context.Context, h *Household, _ map[string]DataSource, fixture AdapterContractFixture) (string, error) {
	sc := fixture.StaleVsNoActivityFreshness
	if sc == nil {
		return "", errors.New("StaleVsNoActivityFreshness scenario is required")
	}
	if sc.NoActivityUpdate.Status != SyncCoverageStatusNoActivity || sc.NoActivityUpdate.NewRecordCount != 0 {
		return "", errors.New("StaleVsNoActivityFreshness NoActivityUpdate must have status=no_activity and newRecordCount=0")
	}
	if sc.FreshAsOf == "" || sc.StaleAsOf == "" {
		return "", errors.New("StaleVsNoActivityFreshness requires FreshAsOf and StaleAsOf dates")
	}

	recorded, err := h.RecordSyncCoverage(ctx, sc.NoActivityUpdate)
	if err != nil {
		return "", fmt.Errorf("record no_activity coverage: %w", err)
	}

	freshAssess, err := h.AssessSourceCoverage(ctx, AssessSourceCoverageRequest{
		AsOf:       sc.FreshAsOf,
		SourceIDs:  []string{sc.NoActivityUpdate.SourceID},
		TargetRefs: nonEmptyTargetRefSlice(sc.NoActivityUpdate.TargetRef),
		Domains:    []DataSourceDomain{sc.NoActivityUpdate.Domain},
	})
	if err != nil {
		return "", fmt.Errorf("assess fresh no_activity coverage: %w", err)
	}
	freshCov, found := findSourceDomainCoverage(freshAssess.Sources, sc.NoActivityUpdate.SourceID, sc.NoActivityUpdate.Domain, sc.NoActivityUpdate.TargetRef)
	if !found {
		return "", errors.New("fresh assessment did not return recorded no_activity tuple")
	}
	if freshCov.EffectiveStatus != EffectiveCoverageNoActivity || !freshCov.Fresh || !freshCov.Ready || freshCov.RequiresAttention {
		return "", fmt.Errorf("at FreshAsOf=%s expected effectiveStatus=no_activity fresh=true ready=true requiresAttention=false, got status=%s fresh=%v ready=%v requiresAttention=%v",
			sc.FreshAsOf, freshCov.EffectiveStatus, freshCov.Fresh, freshCov.Ready, freshCov.RequiresAttention)
	}

	staleAssess, err := h.AssessSourceCoverage(ctx, AssessSourceCoverageRequest{
		AsOf:       sc.StaleAsOf,
		SourceIDs:  []string{sc.NoActivityUpdate.SourceID},
		TargetRefs: nonEmptyTargetRefSlice(sc.NoActivityUpdate.TargetRef),
		Domains:    []DataSourceDomain{sc.NoActivityUpdate.Domain},
	})
	if err != nil {
		return "", fmt.Errorf("assess stale coverage: %w", err)
	}
	staleCov, found := findSourceDomainCoverage(staleAssess.Sources, sc.NoActivityUpdate.SourceID, sc.NoActivityUpdate.Domain, sc.NoActivityUpdate.TargetRef)
	if !found {
		return "", errors.New("stale assessment did not return recorded tuple")
	}
	if staleCov.EffectiveStatus != EffectiveCoverageStale || staleCov.Fresh || staleCov.Ready || !staleCov.RequiresAttention {
		return "", fmt.Errorf("at StaleAsOf=%s expected effectiveStatus=stale fresh=false ready=false requiresAttention=true, got status=%s fresh=%v ready=%v requiresAttention=%v",
			sc.StaleAsOf, staleCov.EffectiveStatus, staleCov.Fresh, staleCov.Ready, staleCov.RequiresAttention)
	}
	if staleCov.StalenessDays == nil || *staleCov.StalenessDays <= staleCov.MaxStaleDays {
		return "", fmt.Errorf("expected stalenessDays > maxStaleDays (%d) at StaleAsOf=%s, got %v",
			staleCov.MaxStaleDays, sc.StaleAsOf, staleCov.StalenessDays)
	}

	detail := fmt.Sprintf("no_activity fresh=true ready=true at %s (maxStaleDays=%d) and transitions to stale at %s (stalenessDays=%d)",
		sc.FreshAsOf, freshCov.MaxStaleDays, sc.StaleAsOf, *staleCov.StalenessDays)

	if sc.PartialFailureUpdate != nil {
		pf := *sc.PartialFailureUpdate
		if pf.Status != SyncCoverageStatusPartialFailure {
			return "", errors.New("PartialFailureUpdate must have status=partial_failure")
		}
		if _, err := h.RecordSyncCoverage(ctx, pf); err != nil {
			return "", fmt.Errorf("record partial_failure coverage: %w", err)
		}
		pfAssess, err := h.AssessSourceCoverage(ctx, AssessSourceCoverageRequest{
			AsOf:       sc.FreshAsOf,
			SourceIDs:  []string{pf.SourceID},
			TargetRefs: nonEmptyTargetRefSlice(pf.TargetRef),
			Domains:    []DataSourceDomain{pf.Domain},
		})
		if err != nil {
			return "", fmt.Errorf("assess partial_failure coverage: %w", err)
		}
		pfCov, found := findSourceDomainCoverage(pfAssess.Sources, pf.SourceID, pf.Domain, pf.TargetRef)
		if !found {
			return "", errors.New("partial_failure assessment did not return recorded tuple")
		}
		if pfCov.EffectiveStatus != EffectiveCoveragePartialFailure || pfCov.Ready || !pfCov.RequiresAttention {
			return "", fmt.Errorf("expected partial_failure ready=false requiresAttention=true, got status=%s ready=%v requiresAttention=%v",
				pfCov.EffectiveStatus, pfCov.Ready, pfCov.RequiresAttention)
		}
		if pfCov.CoveredThrough != recorded.Payload.CoveredThrough || pfCov.LastSuccessfulSyncAt != recorded.Payload.LastSuccessfulSyncAt {
			return "", fmt.Errorf("partial_failure altered prior watermark: got coveredThrough=%q lastSuccessfulSyncAt=%q, want %q / %q",
				pfCov.CoveredThrough, pfCov.LastSuccessfulSyncAt, recorded.Payload.CoveredThrough, recorded.Payload.LastSuccessfulSyncAt)
		}
		if pf.ResumeCursor != "" && pfCov.ResumeCursor != pf.ResumeCursor {
			return "", fmt.Errorf("partial_failure lost resumeCursor: got %q, want %q", pfCov.ResumeCursor, pf.ResumeCursor)
		}
		detail += "; partial_failure preserved prior watermark and resumeCursor"
	}

	if err := verifyHouseholdIntegrity(ctx, h); err != nil {
		return "", err
	}
	return detail, nil
}

func runAdapterCheckMultiSourcePrecedence(ctx context.Context, h *Household, sourceByID map[string]DataSource, fixture AdapterContractFixture) (string, error) {
	sc := fixture.MultiSourcePrecedence
	if sc == nil {
		return "", errors.New("MultiSourcePrecedence scenario is required")
	}
	if sc.AuthoritativeBatch.ItemCount() == 0 || sc.CorroboratingBatch.ItemCount() == 0 || sc.ConflictingBatch.ItemCount() == 0 {
		return "", errors.New("MultiSourcePrecedence requires non-empty AuthoritativeBatch, CorroboratingBatch, and ConflictingBatch")
	}
	if sc.AuthoritativeBatch.SourceID == sc.CorroboratingBatch.SourceID || sc.AuthoritativeBatch.SourceID == sc.ConflictingBatch.SourceID {
		return "", errors.New("MultiSourcePrecedence requires distinct authoritative and secondary sourceIds")
	}
	for label, batch := range map[string]IngestNormalizedBatchRequest{
		"AuthoritativeBatch": sc.AuthoritativeBatch,
		"CorroboratingBatch": sc.CorroboratingBatch,
		"ConflictingBatch":   sc.ConflictingBatch,
	} {
		ds, ok := sourceByID[batch.SourceID]
		if !ok {
			return "", fmt.Errorf("%s sourceId %q is not registered in fixture.Sources", label, batch.SourceID)
		}
		rep, err := ValidateNormalizedBatchOffline(ds, batch)
		if err != nil {
			return "", fmt.Errorf("offline validate %s: %w", label, err)
		}
		if !rep.Valid {
			return "", fmt.Errorf("offline validate %s failed: %s", label, firstValidationIssueSummary(rep))
		}
	}

	authReq := sc.AuthoritativeBatch
	authReq.DryRun = false
	authRes, err := h.IngestNormalizedBatch(ctx, authReq)
	if err != nil {
		return "", fmt.Errorf("commit AuthoritativeBatch: %w", err)
	}
	if !authRes.Ready || !authRes.Applied || authRes.ConflictCount != 0 {
		return "", fmt.Errorf("AuthoritativeBatch expected ready=true applied=true conflictCount=0, got ready=%v applied=%v conflictCount=%d",
			authRes.Ready, authRes.Applied, authRes.ConflictCount)
	}
	stateAfterAuth, err := h.StateSummary(ctx)
	if err != nil {
		return "", fmt.Errorf("read post-authoritative state: %w", err)
	}

	corrReq := sc.CorroboratingBatch
	corrReq.DryRun = false
	corrRes, err := h.IngestNormalizedBatch(ctx, corrReq)
	if err != nil {
		return "", fmt.Errorf("commit CorroboratingBatch: %w", err)
	}
	if !corrRes.Ready || !corrRes.Applied || corrRes.ConflictCount != 0 || corrRes.CorroboratedCount == 0 {
		return "", fmt.Errorf("CorroboratingBatch expected ready=true applied=true corroboratedCount>=1 conflictCount=0, got ready=%v applied=%v corroborated=%d conflictCount=%d",
			corrRes.Ready, corrRes.Applied, corrRes.CorroboratedCount, corrRes.ConflictCount)
	}
	stateAfterCorr, err := h.StateSummary(ctx)
	if err != nil {
		return "", fmt.Errorf("read post-corroboration state: %w", err)
	}
	if stateAfterCorr.Accounts.Count != stateAfterAuth.Accounts.Count ||
		stateAfterCorr.Bank.Count != stateAfterAuth.Bank.Count ||
		stateAfterCorr.Loans.Count != stateAfterAuth.Loans.Count ||
		stateAfterCorr.OtherAssets.Count != stateAfterAuth.OtherAssets.Count {
		return "", errors.New("multi-source corroboration unexpectedly altered canonical account counts")
	}

	confReq := sc.ConflictingBatch
	confReq.DryRun = false
	confRes, err := h.IngestNormalizedBatch(ctx, confReq)
	if err != nil {
		return "", fmt.Errorf("evaluate ConflictingBatch: %w", err)
	}
	if confRes.Ready || confRes.Applied || confRes.ConflictCount == 0 {
		return "", fmt.Errorf("ConflictingBatch expected ready=false applied=false conflictCount>=1, got ready=%v applied=%v conflictCount=%d",
			confRes.Ready, confRes.Applied, confRes.ConflictCount)
	}
	matchedAuthorityConflict := false
	for _, c := range confRes.Conflicts {
		if c.Code == IngestConflictAuthorityConflict &&
			c.ExistingSourceID == sc.AuthoritativeBatch.SourceID &&
			c.IncomingSourceID == sc.ConflictingBatch.SourceID &&
			c.ExistingAuthorityRank > 0 &&
			c.ExistingAuthorityRank < c.IncomingAuthorityRank {
			matchedAuthorityConflict = true
			break
		}
	}
	if !matchedAuthorityConflict {
		return "", fmt.Errorf("expected authority_conflict with existingSource=%q rank < incomingSource=%q rank, got conflicts=%+v",
			sc.AuthoritativeBatch.SourceID, sc.ConflictingBatch.SourceID, confRes.Conflicts)
	}

	stateAfterConf, err := h.StateSummary(ctx)
	if err != nil {
		return "", fmt.Errorf("read post-conflict state: %w", err)
	}
	if stateAfterConf.Digest != stateAfterCorr.Digest {
		return "", errors.New("lower-authority conflicting batch mutated household state")
	}

	detail := fmt.Sprintf("authoritative %q corroborated by %q (%d item(s)) and rejected conflicting lower-authority update with authority_conflict",
		sc.AuthoritativeBatch.SourceID, sc.CorroboratingBatch.SourceID, corrRes.CorroboratedCount)

	if sc.DuplicateRankSource != nil {
		if _, err := h.SaveDataSource(ctx, *sc.DuplicateRankSource); !errors.Is(err, ErrInvalidInput) {
			return "", fmt.Errorf("duplicate (targetRef, domain, authorityRank) registration expected ErrInvalidInput, got %v", err)
		}
		stateAfterDupRank, err := h.StateSummary(ctx)
		if err != nil {
			return "", fmt.Errorf("read post-duplicate-rank state: %w", err)
		}
		if stateAfterDupRank.Digest != stateAfterConf.Digest {
			return "", errors.New("rejected duplicate-rank DataSource mutated household state")
		}
		detail += "; duplicate authorityRank rejected fail-closed"
	}

	if err := verifyHouseholdIntegrity(ctx, h); err != nil {
		return "", err
	}
	return detail, nil
}

func runAdapterCheckSecretCredentialRejection(ctx context.Context, h *Household, sourceByID map[string]DataSource, fixture AdapterContractFixture) (string, error) {
	sc := fixture.SecretCredentialRejection
	if sc == nil {
		return "", errors.New("SecretCredentialRejection scenario is required")
	}
	if len(sc.SecretTokens) == 0 {
		return "", errors.New("SecretCredentialRejection requires at least one non-empty SecretTokens entry to verify zero-echo redaction")
	}
	for i, tok := range sc.SecretTokens {
		if strings.TrimSpace(tok) == "" {
			return "", fmt.Errorf("SecretTokens[%d] must be nonblank", i)
		}
	}

	stateBefore, err := h.StateSummary(ctx)
	if err != nil {
		return "", fmt.Errorf("read pre-secret state: %w", err)
	}

	// Pick the matching registered source for offline validation, falling back to
	// the first registered source when SecretBatch.SourceID itself is tainted.
	offlineSource, ok := sourceByID[sc.SecretBatch.SourceID]
	if !ok {
		offlineSource = fixture.Sources[0].Payload
	}

	offlineReport, err := ValidateNormalizedBatchOffline(offlineSource, sc.SecretBatch)
	if err != nil {
		return "", fmt.Errorf("offline validation returned unexpected error: %w", err)
	}
	if offlineReport.Valid || !offlineReport.SecretRejected {
		return "", fmt.Errorf("ValidateNormalizedBatchOffline failed to reject secret-bearing batch (valid=%v secretRejected=%v issues=%d)",
			offlineReport.Valid, offlineReport.SecretRejected, len(offlineReport.Issues))
	}
	foundSecretIssue := false
	for _, issue := range offlineReport.Issues {
		if issue.Code == AdapterValidationCodeSecretMaterialRejected {
			foundSecretIssue = true
		}
		for _, tok := range sc.SecretTokens {
			if strings.Contains(issue.Message, tok) || strings.Contains(issue.FieldPath, tok) || strings.Contains(issue.ExternalRecordID, tok) {
				return "", errors.New("ValidateNormalizedBatchOffline echoed a secret token in AdapterValidationReport")
			}
		}
	}
	if !foundSecretIssue {
		return "", errors.New("ValidateNormalizedBatchOffline did not emit secret_material_rejected issue code")
	}
	for _, tok := range sc.SecretTokens {
		if strings.Contains(offlineReport.SourceID, tok) {
			return "", errors.New("ValidateNormalizedBatchOffline echoed a secret token in report.SourceID")
		}
	}

	ingestReq := sc.SecretBatch
	ingestReq.DryRun = false
	if _, err := h.IngestNormalizedBatch(ctx, ingestReq); !errors.Is(err, ErrInvalidInput) {
		return "", fmt.Errorf("IngestNormalizedBatch expected ErrInvalidInput on secret-bearing batch, got %v", err)
	} else {
		for _, tok := range sc.SecretTokens {
			if strings.Contains(err.Error(), tok) {
				return "", errors.New("IngestNormalizedBatch echoed a secret token in returned error")
			}
		}
	}

	if sc.SecretSource != nil {
		srcReport, err := ValidateNormalizedBatchOffline(sc.SecretSource.Payload, IngestNormalizedBatchRequest{SourceID: sc.SecretSource.Payload.ID})
		if err != nil {
			return "", fmt.Errorf("offline validate SecretSource: %w", err)
		}
		if srcReport.Valid || !srcReport.SecretRejected {
			return "", errors.New("ValidateNormalizedBatchOffline failed to reject secret-bearing DataSource")
		}
		for _, issue := range srcReport.Issues {
			for _, tok := range sc.SecretTokens {
				if strings.Contains(issue.Message, tok) || strings.Contains(issue.FieldPath, tok) {
					return "", errors.New("ValidateNormalizedBatchOffline echoed a secret token while validating SecretSource")
				}
			}
		}
		if _, err := h.SaveDataSource(ctx, *sc.SecretSource); !errors.Is(err, ErrInvalidInput) {
			return "", fmt.Errorf("SaveDataSource expected ErrInvalidInput on secret-bearing source, got %v", err)
		} else {
			for _, tok := range sc.SecretTokens {
				if strings.Contains(err.Error(), tok) {
					return "", errors.New("SaveDataSource echoed a secret token in returned error")
				}
			}
		}
	}

	stateAfter, err := h.StateSummary(ctx)
	if err != nil {
		return "", fmt.Errorf("read post-secret state: %w", err)
	}
	if stateAfter.Digest != stateBefore.Digest {
		return "", errors.New("rejected secret-bearing payload mutated household state")
	}

	return fmt.Sprintf("rejected secret/credential payloads offline and live with ErrInvalidInput, 0 echoed tokens, and 0 state mutations (%d token(s) guarded)",
		len(sc.SecretTokens)), nil
}

func runAdapterCheckFailClosedConflictRollback(ctx context.Context, h *Household, _ map[string]DataSource, fixture AdapterContractFixture) (string, error) {
	sc := fixture.FailClosedConflictRollback
	if sc == nil {
		return "", errors.New("FailClosedConflictRollback scenario is required")
	}
	if sc.ConflictingBatch.ItemCount() < 2 {
		return "", errors.New("FailClosedConflictRollback ConflictingBatch must contain at least 2 items (valid item + conflicting item) to verify atomic rollback")
	}

	for i, setupBatch := range sc.SetupBatches {
		req := setupBatch
		req.DryRun = false
		res, err := h.IngestNormalizedBatch(ctx, req)
		if err != nil {
			return "", fmt.Errorf("commit SetupBatches[%d]: %w", i, err)
		}
		if !res.Ready || !res.Applied || res.ConflictCount != 0 {
			return "", fmt.Errorf("SetupBatches[%d] expected ready=true applied=true conflictCount=0, got ready=%v applied=%v conflictCount=%d",
				i, res.Ready, res.Applied, res.ConflictCount)
		}
	}

	stateBefore, err := h.StateSummary(ctx)
	if err != nil {
		return "", fmt.Errorf("read pre-rollback state: %w", err)
	}

	req := sc.ConflictingBatch
	req.DryRun = false
	res, err := h.IngestNormalizedBatch(ctx, req)
	if err != nil {
		return "", fmt.Errorf("IngestNormalizedBatch returned unexpected error instead of structured conflict rollback: %w", err)
	}
	if res.Ready || res.Applied || res.ConflictCount == 0 {
		return "", fmt.Errorf("ConflictingBatch expected ready=false applied=false conflictCount>=1, got ready=%v applied=%v conflictCount=%d",
			res.Ready, res.Applied, res.ConflictCount)
	}
	if res.AppliedCount != 0 || res.PendingCount != 0 || res.PromotedCount != 0 || res.ExpiredCount != 0 || res.Coverage != nil {
		return "", fmt.Errorf("rolled-back batch must report zero applied/pending/promoted/expired counts and nil coverage, got applied=%d pending=%d promoted=%d expired=%d coverage=%v",
			res.AppliedCount, res.PendingCount, res.PromotedCount, res.ExpiredCount, res.Coverage != nil)
	}

	stateAfter, err := h.StateSummary(ctx)
	if err != nil {
		return "", fmt.Errorf("read post-rollback state: %w", err)
	}
	if stateAfter.Digest != stateBefore.Digest {
		return "", errors.New("conflicting batch partially mutated household state instead of rolling back atomically")
	}

	if err := verifyHouseholdIntegrity(ctx, h); err != nil {
		return "", err
	}
	return fmt.Sprintf("rolled back %d-item mixed batch atomically on %d conflict(s) with 0 canonical, source-record, or coverage mutations",
		req.ItemCount(), res.ConflictCount), nil
}

func verifyHouseholdIntegrity(ctx context.Context, h *Household) error {
	v, err := h.Verify(ctx)
	if err != nil {
		return fmt.Errorf("verify household integrity: %w", err)
	}
	if !v.Valid {
		return fmt.Errorf("household integrity verification failed with %d issue(s): %+v", len(v.Issues), v.Issues[0])
	}
	return nil
}

func canonicalLedgersMatch(a, b HouseholdState) bool {
	return a.Budget.Digest == b.Budget.Digest &&
		a.Bank.Digest == b.Bank.Digest &&
		a.Envelopes.Digest == b.Envelopes.Digest &&
		a.Loans.Digest == b.Loans.Digest &&
		a.Accounts.Digest == b.Accounts.Digest &&
		a.Quotes.Digest == b.Quotes.Digest &&
		a.OtherAssets.Digest == b.OtherAssets.Digest
}

func findSourceDomainCoverage(rows []SourceDomainCoverage, sourceID string, domain DataSourceDomain, targetRef SourceTargetRef) (SourceDomainCoverage, bool) {
	canonRef := targetRef
	if !targetRef.IsEmpty() {
		if parsed, err := ParseSourceTargetRef(string(targetRef)); err == nil {
			canonRef = parsed
		}
	}
	for _, row := range rows {
		if row.SourceID == sourceID && row.Domain == domain && row.TargetRef == canonRef {
			return row, true
		}
	}
	return SourceDomainCoverage{}, false
}

func findTargetCoverageSummary(rows []TargetCoverageSummary, targetRef SourceTargetRef, domain DataSourceDomain) (TargetCoverageSummary, bool) {
	canonRef := targetRef
	if !targetRef.IsEmpty() {
		if parsed, err := ParseSourceTargetRef(string(targetRef)); err == nil {
			canonRef = parsed
		}
	}
	for _, row := range rows {
		if row.TargetRef == canonRef && row.Domain == domain {
			return row, true
		}
	}
	return TargetCoverageSummary{}, false
}

func nonEmptyTargetRefSlice(ref SourceTargetRef) []SourceTargetRef {
	if ref.IsEmpty() {
		return nil
	}
	return []SourceTargetRef{ref}
}

func firstValidationIssueSummary(rep AdapterValidationReport) string {
	if len(rep.Issues) == 0 {
		return "unknown validation issue"
	}
	first := rep.Issues[0]
	if first.FieldPath != "" {
		return fmt.Sprintf("[%s] %s: %s", first.Code, first.FieldPath, first.Message)
	}
	return fmt.Sprintf("[%s] %s", first.Code, first.Message)
}

func validatePayrollConservationOffline(item NormalizedPayrollObservation) error {
	var deductionSum USD
	anyItemized := false
	for _, d := range []*USD{
		item.FederalTaxWithheld,
		item.StateTaxWithheld,
		item.SocialSecurityTax,
		item.MedicareTax,
		item.PreTaxRetirement,
		item.RothRetirement,
		item.HSAContribution,
		item.HealthInsurance,
		item.OtherDeductions,
	} {
		if d == nil {
			continue
		}
		anyItemized = true
		var err error
		deductionSum, err = addMoney(deductionSum, *d)
		if err != nil {
			return err
		}
	}
	if anyItemized {
		expectedNet, err := moneyDifference(item.GrossPay, deductionSum)
		if err != nil {
			return err
		}
		if expectedNet.Cents() != item.NetPay.Cents() {
			return contractjson.At("netPay", fmt.Errorf("exact-cent payroll conservation violated: grossPay minus itemized deductions equals %s, not %s", expectedNet.String(), item.NetPay.String()))
		}
		return nil
	}
	if item.NetPay.Cents() > item.GrossPay.Cents() {
		return contractjson.At("netPay", fmt.Errorf("netPay %s cannot exceed grossPay %s", item.NetPay.String(), item.GrossPay.String()))
	}
	return nil
}

func classifyBindingErrorCode(err error) string {
	if err == nil {
		return AdapterValidationCodeInvalidItemPayload
	}
	msg := err.Error()
	if strings.Contains(msg, "has no active binding") {
		return AdapterValidationCodeUnboundTarget
	}
	if strings.Contains(msg, "does not support domain") {
		return AdapterValidationCodeUnsupportedDomain
	}
	return AdapterValidationCodeInvalidItemPayload
}

func classifyOfflineValidationError(err error, fallbackCode string) (code, pointer, message string, isSecret bool) {
	pointer, _ = InputPointer(err)
	message = err.Error()
	if isSecretMaterialValidationError(message) {
		return AdapterValidationCodeSecretMaterialRejected, pointer, message, true
	}
	return fallbackCode, pointer, message, false
}

func isSecretMaterialValidationError(msg string) bool {
	for _, phrase := range []string{
		"must not contain PEM or armored private key material",
		"must not contain HD extended private key material",
		"must not contain WIF private key material",
		"must not contain Nostr secret key material",
		"must not contain age secret key material",
		"must not contain 256-bit hexadecimal private key material",
		"must not contain BIP-39 seed phrase or mnemonic material",
		"must not contain seed phrase, mnemonic, or private key labels",
		"must not contain credential-bearing URLs",
		"must not contain sensitive credential query parameters",
		"must not contain authorization headers or bearer/basic credentials",
		"must not contain JWT credentials",
		"must not contain provider API tokens or live keys",
		"must not contain credential assignment labels",
	} {
		if strings.Contains(msg, phrase) {
			return true
		}
	}
	return false
}

func joinJSONPointer(prefix, suffix string) string {
	if prefix == "" {
		return suffix
	}
	if suffix == "" {
		return prefix
	}
	if strings.HasPrefix(suffix, "/") {
		return prefix + suffix
	}
	return prefix + "/" + suffix
}
