package cli

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
	"github.com/KameronKales/planfi-cli/planning"
)

func init() {
	registerOperation(operation[planning.PaycheckPaceRequest, planning.PaycheckPaceResult](
		"forecast",
		"check-paycheck-pace",
		"Check mid-year U.S. W-2 paycheck federal tax withholding drift, IRC §6654 safe harbor, Form W-4 Step 4(c) adjustments, 401(k) deferral and employer-match cap-out pace, and IRC §223 HSA contribution pace.",
		"read",
	))
	registerOperationDispatcher(dispatchPaycheckPaceOp)
}

func dispatchPaycheckPaceOp(ctx context.Context, path string, op string, raw []byte) (any, error, bool) {
	switch op {
	case "check-paycheck-pace":
		var q planning.PaycheckPaceRequest
		if err := json.Unmarshal(raw, &q); err != nil {
			return nil, contractjson.Invalid(err), true
		}
		if q.UseTaxYearPosition {
			res, err := withHousehold(withReadOnlyHousehold(ctx), path, func(h *planning.Household) (any, error) {
				return h.CheckPaycheckPace(ctx, q)
			})
			return res, err, true
		}
		target, useHousehold, err := paycheckPaceHouseholdTarget(path)
		if err != nil {
			return nil, err, true
		}
		if useHousehold {
			res, err := withHousehold(withReadOnlyHousehold(ctx), target, func(h *planning.Household) (any, error) {
				return h.CheckPaycheckPace(ctx, q)
			})
			return res, err, true
		}
		res, err := planning.CheckPaycheckPace(ctx, q)
		return res, err, true
	default:
		return nil, nil, false
	}
}

// paycheckPaceHouseholdTarget determines whether check-paycheck-pace should
// open an existing household store read-only for optional HouseholdMandate
// hydration or fall back directly to stateless planning.CheckPaycheckPace
// without ever creating or touching a database file on disk.
func paycheckPaceHouseholdTarget(path string) (string, bool, error) {
	target := strings.TrimSpace(storage.Target(path))
	if target == "" {
		return "", false, nil
	}
	if storage.Scheme(target) != "" {
		return target, true, nil
	}
	resolved, err := storage.Path(target)
	if err != nil {
		return "", false, err
	}
	info, err := os.Stat(resolved)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", false, nil
		}
		return "", false, err
	}
	if !info.Mode().IsRegular() || info.Size() == 0 {
		return "", false, nil
	}
	return target, true, nil
}
