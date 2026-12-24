package cli

import (
	"context"

	"github.com/KameronKales/planfi-cli/planning"
)

func init() {
	registerOperation(operation[planning.HouseholdGraphRequest, planning.HouseholdGraphResult](
		"packets",
		"household-graph",
		"Project a deterministic, insertion-order-invariant HouseholdGraph/v1 snapshot (typed nodes, referentially intact edges, scoped health flags, and post-redaction SHA-256 GraphDigest) under a read-only ViewScope projection (redaction only, not authentication or write authorization).",
		"read",
	))
	registerOperation(operation[planning.ExportPacketRequest, planning.ExportPacketResult](
		"packets",
		"export-packet",
		"Export a self-contained read-only spouse, continuity, ownership, cpa, or estate packet in json (default), CSP-hardened html, or standalone svg (ownership/estate only) format under an explicit or role-default ViewScope projection (redaction only, not authentication or write authorization).",
		"read",
	))

	registerOperationDispatcher(dispatchPacketsOp)
}

func dispatchPacketsOp(ctx context.Context, path, op string, raw []byte) (any, error, bool) {
	switch op {
	case "household-graph":
		var q planning.HouseholdGraphRequest
		if err := decodeContractObjectJSON(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(withReadOnlyHousehold(ctx), path, func(h *planning.Household) (any, error) {
			return h.HouseholdGraph(ctx, q)
		})
		return res, err, true
	case "export-packet":
		var q planning.ExportPacketRequest
		if err := decodeContractObjectJSON(raw, &q); err != nil {
			return nil, err, true
		}
		res, err := withHousehold(withReadOnlyHousehold(ctx), path, func(h *planning.Household) (any, error) {
			out, err := h.ExportPacket(ctx, q)
			if err != nil {
				return nil, err
			}
			if out.Format == planning.PacketFormatHTML {
				if err := RenderExportPacketHTML(&out); err != nil {
					return nil, err
				}
			}
			return out, nil
		})
		return res, err, true
	default:
		return nil, nil, false
	}
}
