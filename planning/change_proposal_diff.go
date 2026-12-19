package planning

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
)

// computeCanonicalFieldChanges computes a pure, deterministic, leaf-level
// RFC 6901 JSON Pointer diff between two canonical JSON record representations.
//
// Either before (create) or after (archive) may be empty/nil; when both are
// empty an empty non-nil slice is returned. Non-empty inputs must each be a
// single valid JSON object without duplicate keys. Numbers are decoded via
// json.Decoder.UseNumber so exact numeric representations are preserved without
// float64 conversion. Returned entries are strictly sorted in ascending RFC
// 6901 pointer order and byte-identical across runs and platforms.
func computeCanonicalFieldChanges(before, after json.RawMessage) ([]ChangeProposalFieldChange, error) {
	beforeTrim := bytes.TrimSpace(before)
	afterTrim := bytes.TrimSpace(after)

	if len(beforeTrim) == 0 && len(afterTrim) == 0 {
		return []ChangeProposalFieldChange{}, nil
	}

	var (
		beforeObj     map[string]any
		afterObj      map[string]any
		beforePresent bool
		afterPresent  bool
		err           error
	)
	if len(beforeTrim) > 0 {
		beforeObj, err = decodeCanonicalDiffObject("before", beforeTrim)
		if err != nil {
			return nil, err
		}
		beforePresent = true
	}
	if len(afterTrim) > 0 {
		afterObj, err = decodeCanonicalDiffObject("after", afterTrim)
		if err != nil {
			return nil, err
		}
		afterPresent = true
	}

	changes := make([]ChangeProposalFieldChange, 0)
	if err := appendCanonicalFieldChanges("", beforePresent, beforeObj, afterPresent, afterObj, &changes); err != nil {
		return nil, err
	}
	slices.SortFunc(changes, func(a, b ChangeProposalFieldChange) int {
		return strings.Compare(a.Pointer, b.Pointer)
	})
	return changes, nil
}

func decodeCanonicalDiffObject(label string, raw []byte) (map[string]any, error) {
	if bytes.Equal(raw, []byte("null")) {
		return nil, contractjson.Invalid(fmt.Errorf("%s must be a JSON object, not null", label))
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	val, err := contractjson.ReadValue(dec)
	if err != nil {
		return nil, contractjson.Invalid(fmt.Errorf("%s: %w", label, err))
	}
	obj, ok := val.(map[string]any)
	if !ok {
		return nil, contractjson.Invalid(fmt.Errorf("%s must be a JSON object", label))
	}
	return obj, nil
}

func appendCanonicalFieldChanges(
	pointer string,
	beforePresent bool,
	beforeVal any,
	afterPresent bool,
	afterVal any,
	out *[]ChangeProposalFieldChange,
) error {
	switch {
	case !beforePresent && afterPresent:
		return appendAddedLeafChanges(pointer, afterVal, out)
	case beforePresent && !afterPresent:
		return appendRemovedLeafChanges(pointer, beforeVal, out)
	case !beforePresent && !afterPresent:
		return nil
	}

	// Both beforeVal and afterVal are present.
	beforeMap, beforeIsMap := beforeVal.(map[string]any)
	afterMap, afterIsMap := afterVal.(map[string]any)
	if beforeIsMap && afterIsMap {
		keys := unionSortedKeys(beforeMap, afterMap)
		for _, k := range keys {
			bv, bOK := beforeMap[k]
			av, aOK := afterMap[k]
			childPtr := pointer + "/" + contractjson.Escape(k)
			if err := appendCanonicalFieldChanges(childPtr, bOK, bv, aOK, av, out); err != nil {
				return err
			}
		}
		return nil
	}

	beforeArr, beforeIsArr := beforeVal.([]any)
	afterArr, afterIsArr := afterVal.([]any)
	if beforeIsArr && afterIsArr {
		maxLen := len(beforeArr)
		if len(afterArr) > maxLen {
			maxLen = len(afterArr)
		}
		for i := 0; i < maxLen; i++ {
			childPtr := pointer + "/" + strconv.Itoa(i)
			bOK := i < len(beforeArr)
			aOK := i < len(afterArr)
			var bv, av any
			if bOK {
				bv = beforeArr[i]
			}
			if aOK {
				av = afterArr[i]
			}
			if err := appendCanonicalFieldChanges(childPtr, bOK, bv, aOK, av, out); err != nil {
				return err
			}
		}
		return nil
	}

	beforeRaw, err := marshalCanonicalDiffValue(beforeVal)
	if err != nil {
		return err
	}
	afterRaw, err := marshalCanonicalDiffValue(afterVal)
	if err != nil {
		return err
	}
	if bytes.Equal(beforeRaw, afterRaw) {
		return nil
	}
	*out = append(*out, ChangeProposalFieldChange{
		Pointer: pointer,
		Kind:    ChangeProposalFieldReplace,
		Before:  beforeRaw,
		After:   afterRaw,
	})
	return nil
}

func appendAddedLeafChanges(pointer string, val any, out *[]ChangeProposalFieldChange) error {
	switch typed := val.(type) {
	case map[string]any:
		if len(typed) == 0 {
			if pointer == "" {
				return nil
			}
			*out = append(*out, ChangeProposalFieldChange{
				Pointer: pointer,
				Kind:    ChangeProposalFieldAdd,
				After:   json.RawMessage(`{}`),
			})
			return nil
		}
		keys := sortedMapKeys(typed)
		for _, k := range keys {
			childPtr := pointer + "/" + contractjson.Escape(k)
			if err := appendAddedLeafChanges(childPtr, typed[k], out); err != nil {
				return err
			}
		}
		return nil
	case []any:
		if len(typed) == 0 {
			*out = append(*out, ChangeProposalFieldChange{
				Pointer: pointer,
				Kind:    ChangeProposalFieldAdd,
				After:   json.RawMessage(`[]`),
			})
			return nil
		}
		for i, elem := range typed {
			childPtr := pointer + "/" + strconv.Itoa(i)
			if err := appendAddedLeafChanges(childPtr, elem, out); err != nil {
				return err
			}
		}
		return nil
	default:
		raw, err := marshalCanonicalDiffValue(val)
		if err != nil {
			return err
		}
		*out = append(*out, ChangeProposalFieldChange{
			Pointer: pointer,
			Kind:    ChangeProposalFieldAdd,
			After:   raw,
		})
		return nil
	}
}

func appendRemovedLeafChanges(pointer string, val any, out *[]ChangeProposalFieldChange) error {
	switch typed := val.(type) {
	case map[string]any:
		if len(typed) == 0 {
			if pointer == "" {
				return nil
			}
			*out = append(*out, ChangeProposalFieldChange{
				Pointer: pointer,
				Kind:    ChangeProposalFieldRemove,
				Before:  json.RawMessage(`{}`),
			})
			return nil
		}
		keys := sortedMapKeys(typed)
		for _, k := range keys {
			childPtr := pointer + "/" + contractjson.Escape(k)
			if err := appendRemovedLeafChanges(childPtr, typed[k], out); err != nil {
				return err
			}
		}
		return nil
	case []any:
		if len(typed) == 0 {
			*out = append(*out, ChangeProposalFieldChange{
				Pointer: pointer,
				Kind:    ChangeProposalFieldRemove,
				Before:  json.RawMessage(`[]`),
			})
			return nil
		}
		for i, elem := range typed {
			childPtr := pointer + "/" + strconv.Itoa(i)
			if err := appendRemovedLeafChanges(childPtr, elem, out); err != nil {
				return err
			}
		}
		return nil
	default:
		raw, err := marshalCanonicalDiffValue(val)
		if err != nil {
			return err
		}
		*out = append(*out, ChangeProposalFieldChange{
			Pointer: pointer,
			Kind:    ChangeProposalFieldRemove,
			Before:  raw,
		})
		return nil
	}
}

func sortedMapKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

func unionSortedKeys(a, b map[string]any) []string {
	seen := make(map[string]struct{}, len(a)+len(b))
	keys := make([]string, 0, len(a)+len(b))
	for k := range a {
		seen[k] = struct{}{}
		keys = append(keys, k)
	}
	for k := range b {
		if _, ok := seen[k]; !ok {
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	return keys
}

func marshalCanonicalDiffValue(val any) (json.RawMessage, error) {
	raw, err := json.Marshal(val)
	if err != nil {
		return nil, contractjson.Invalid(errors.New("failed to serialize canonical diff value"))
	}
	return json.RawMessage(raw), nil
}
