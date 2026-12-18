package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/planning"
)

const (
	otherAssetCivilDatePattern = `^(19[0-9]{2}|20[0-9]{2}|21[0-9]{2})-(0[1-9]|1[0-2])-(0[1-9]|[12][0-9]|3[01])$`
)

type otherAssetIDRequest struct {
	ID string `json:"id"`
}

func decodeContractObjectJSON(raw []byte, dst any) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return contractjson.Invalid(errors.New("expected a JSON object"))
	}
	if err := json.Unmarshal(trimmed, dst); err != nil {
		return contractjson.Invalid(err)
	}
	return nil
}

func init() {
	registerOperation(operation[planning.SaveOtherAssetRequest, planning.VersionedEnvelope[planning.OtherAsset]](
		"brokerage",
		"save-other-asset",
		"Create or replace a versioned alternative, private, or tangible asset (private business, vehicle, boat, collectible, self-custody crypto metadata, or promissory note) with optimistic expectedRevision locking and secret rejection.",
		"write",
	))
	registerOperation(operation[otherAssetIDRequest, planning.VersionedEnvelope[planning.OtherAsset]](
		"brokerage",
		"get-other-asset",
		"Read one active other asset envelope by stable ID.",
		"read",
	))
	registerOperation(operation[planning.ListOtherAssetsRequest, []planning.VersionedEnvelope[planning.OtherAsset]](
		"brokerage",
		"list-other-assets",
		"List active other asset envelopes ordered by ascending ID, optionally filtered by kind, hiding tombstoned records.",
		"read",
	))
	registerOperation(operation[planning.ArchiveOtherAssetRequest, planning.VersionedEnvelope[planning.OtherAsset]](
		"brokerage",
		"archive-other-asset",
		"Tombstone an active other asset at its observed revision while preserving immutable revision history and reserving its ID.",
		"write",
	))

	registerOperationDispatcher(dispatchOtherAssetsOp)

	for _, name := range []string{
		"save-other-asset",
		"get-other-asset",
		"list-other-assets",
		"archive-other-asset",
	} {
		opName := name
		registerOperationSchema(opName, func(root schema, request bool) {
			otherAssetsContractSchema(root, opName, request)
		})
	}
}

func dispatchOtherAssetsOp(ctx context.Context, path, op string, raw []byte) (any, error, bool) {
	switch op {
	case "save-other-asset":
		var q planning.SaveOtherAssetRequest
		if err := decodeContractObjectJSON(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) {
			return h.SaveOtherAsset(ctx, q)
		})
		return res, err, true
	case "get-other-asset":
		var q otherAssetIDRequest
		if err := contractjson.Object(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(withReadOnlyHousehold(ctx), path, func(h *planning.Household) (any, error) {
			return h.GetOtherAsset(ctx, q.ID)
		})
		return res, err, true
	case "list-other-assets":
		var q planning.ListOtherAssetsRequest
		if err := decodeContractObjectJSON(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(withReadOnlyHousehold(ctx), path, func(h *planning.Household) (any, error) {
			return h.ListOtherAssets(ctx, q)
		})
		return res, err, true
	case "archive-other-asset":
		var q planning.ArchiveOtherAssetRequest
		if err := decodeContractObjectJSON(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(ctx, path, func(h *planning.Household) (any, error) {
			return h.ArchiveOtherAsset(ctx, q)
		})
		return res, err, true
	default:
		return nil, nil, false
	}
}

func otherAssetIDSchema() schema {
	return schema{
		"type":        "string",
		"pattern":     realEstateSlugPattern,
		"description": "Stable lowercase asset slug matching ^[a-z0-9][a-z0-9._-]{0,63}$.",
	}
}

func otherAssetKindSchema() schema {
	return schema{
		"type": "string",
		"enum": []string{
			string(planning.OtherAssetPrivateBusiness),
			string(planning.OtherAssetVehicle),
			string(planning.OtherAssetBoat),
			string(planning.OtherAssetCollectible),
			string(planning.OtherAssetCryptoCustody),
			string(planning.OtherAssetNote),
		},
	}
}

func otherAssetCivilDateSchema() schema {
	return schema{
		"type":    "string",
		"format":  "date",
		"pattern": otherAssetCivilDatePattern,
	}
}

func otherAssetPayloadSchema() schema {
	valUSD := nonNegativeUSDSchema()
	valUSD["description"] = "Optional exact-cent USD valuation (>= $0.00, <= $1,000,000,000.00). Must be paired with valuedAsOf; omit both for an unvalued asset."
	basisUSD := nonNegativeUSDSchema()
	basisUSD["description"] = "Optional exact-cent USD cost basis (>= $0.00, <= $1,000,000,000.00); never enters household net worth."
	out := objectSchema(schema{
		"id":   otherAssetIDSchema(),
		"kind": otherAssetKindSchema(),
		"name": schema{
			"type":        "string",
			"minLength":   1,
			"maxLength":   160,
			"pattern":     `\S`,
			"description": "Display name (1-160 UTF-8 bytes, nonblank, no secrets or control characters).",
		},
		"valuationUsd": valUSD,
		"valuedAsOf":   otherAssetCivilDateSchema(),
		"costBasisUsd": basisUSD,
		"custodyNote": schema{
			"type":        "string",
			"maxLength":   2048,
			"description": "Optional non-sensitive custody note (max 2,048 UTF-8 bytes; private keys, BIP-39 seed phrases, and secret material are rejected).",
		},
		"documentRefIds": schema{
			"type":        "array",
			"maxItems":    100,
			"uniqueItems": true,
			"items":       documentIDSchema(),
			"description": "Optional list of up to 100 unique active C2 DocumentRef IDs, persisted sorted in ascending byte order.",
		},
	}, "id", "kind", "name")
	out["dependentRequired"] = schema{
		"valuationUsd": []string{"valuedAsOf"},
		"valuedAsOf":   []string{"valuationUsd"},
	}
	return out
}

func otherAssetsContractSchema(root schema, name string, request bool) {
	if !request {
		switch name {
		case "save-other-asset", "get-other-asset":
			refineDocumentEnvelopeSchema(root, otherAssetPayloadSchema(), string(planning.EnvelopeStatusActive))
		case "list-other-assets":
			refineDocumentEnvelopeSchema(root["items"].(schema), otherAssetPayloadSchema(), string(planning.EnvelopeStatusActive))
		case "archive-other-asset":
			refineDocumentEnvelopeSchema(root, otherAssetPayloadSchema(), string(planning.EnvelopeStatusTombstoned))
		}
		return
	}

	fields, _ := root["properties"].(schema)
	switch name {
	case "save-other-asset":
		refineDocumentMutationEnvelopeFields(fields)
		fields["payload"] = otherAssetPayloadSchema()
	case "get-other-asset":
		fields["id"] = otherAssetIDSchema()
	case "list-other-assets":
		fields["kind"] = otherAssetKindSchema()
	case "archive-other-asset":
		refineDocumentMutationEnvelopeFields(fields)
		fields["id"] = otherAssetIDSchema()
	}
}
