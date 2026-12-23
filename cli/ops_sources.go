package cli

import (
	"context"

	"github.com/KameronKales/planfi-cli/planning"
)

func init() {
	registerOperation(operation[planning.ArchiveDataSourceRequest, planning.VersionedEnvelope[planning.DataSource]](
		"sources",
		"archive-data-source",
		"Tombstone an active DataSource at its observed expectedRevision while preserving immutable revision history and historical SyncCoverage/SourceRecord audit evidence.",
		"write",
	))
	registerOperation(operation[planning.AssessSourceCoverageRequest, planning.AssessSourceCoverageResult](
		"sources",
		"assess-source-coverage",
		"Evaluate deterministic per-source and multi-source target coverage, 8-state freshness readiness, coalesced gaps, pending counts, and unbound active household targets inside one read-only snapshot.",
		"read",
	))
	registerOperation(operation[planning.GetDataSourceRequest, planning.VersionedEnvelope[planning.DataSource]](
		"sources",
		"get-data-source",
		"Read one active DataSource envelope by canonical ID, or resolve its bi-temporal revision effective as of an optional YYYY-MM-DD civil date.",
		"read",
	))
	registerOperation(operation[planning.IngestNormalizedBatchRequest, planning.IngestNormalizedBatchResult](
		"sources",
		"ingest-normalized-batch",
		"Validate (dryRun) or atomically ingest a provider-independent normalized batch of bank transactions/balances, card statements, brokerage activities, account valuations, quotes, liability balances, payroll observations, and optional SyncCoverage update with fail-closed conflict rollback.",
		"action-dependent",
	))
	registerOperation(operation[planning.ListDataSourcesRequest, []planning.VersionedEnvelope[planning.DataSource]](
		"sources",
		"list-data-sources",
		"List DataSource envelopes ordered by ascending ID, optionally filtered by canonical targetRef, domain, kind, and archive inclusion.",
		"read",
	))
	registerOperation(operation[planning.RecordSyncCoverageRequest, planning.VersionedEnvelope[planning.SyncCoverage]](
		"sources",
		"record-sync-coverage",
		"Record one per-source, per-domain SyncCoverage watermark/status update with coalesced coveredWindows, failed-window gap tracking, and non-regression backfill guards.",
		"write",
	))
	registerOperation(operation[planning.SaveDataSourceRequest, planning.VersionedEnvelope[planning.DataSource]](
		"sources",
		"save-data-source",
		"Create or replace a versioned DataSource registry record binding external financial sources to canonical household targets with per-domain authority ranks, freshness policies, and credential hygiene.",
		"write",
	))

	registerOperationDispatcher(dispatchSourcesOp)
}

func dispatchSourcesOp(ctx context.Context, path, op string, raw []byte) (any, error, bool) {
	switch op {
	case "archive-data-source":
		var q planning.ArchiveDataSourceRequest
		if err := decodeContractObjectJSON(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) {
			return h.ArchiveDataSource(ctx, q)
		})
		return res, err, true
	case "assess-source-coverage":
		var q planning.AssessSourceCoverageRequest
		if err := decodeContractObjectJSON(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(withReadOnlyHousehold(ctx), path, func(h *planning.Household) (any, error) {
			return h.AssessSourceCoverage(ctx, q)
		})
		return res, err, true
	case "get-data-source":
		var q planning.GetDataSourceRequest
		if err := decodeContractObjectJSON(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(withReadOnlyHousehold(ctx), path, func(h *planning.Household) (any, error) {
			return h.GetDataSource(ctx, q)
		})
		return res, err, true
	case "ingest-normalized-batch":
		var q planning.IngestNormalizedBatchRequest
		if err := decodeContractObjectJSON(raw, &q); err != nil {
			return nil, err, true
		}
		opCtx := ctx
		if q.DryRun {
			opCtx = withReadOnlyHousehold(ctx)
		}
		res, err := withHousehold(opCtx, path, func(h *planning.Household) (any, error) {
			return h.IngestNormalizedBatch(ctx, q)
		})
		return res, err, true
	case "list-data-sources":
		var q planning.ListDataSourcesRequest
		if err := decodeContractObjectJSON(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(withReadOnlyHousehold(ctx), path, func(h *planning.Household) (any, error) {
			return h.ListDataSources(ctx, q)
		})
		return res, err, true
	case "record-sync-coverage":
		var q planning.RecordSyncCoverageRequest
		if err := decodeContractObjectJSON(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) {
			return h.RecordSyncCoverage(ctx, q)
		})
		return res, err, true
	case "save-data-source":
		var q planning.SaveDataSourceRequest
		if err := decodeContractObjectJSON(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) {
			return h.SaveDataSource(ctx, q)
		})
		return res, err, true
	default:
		return nil, nil, false
	}
}
