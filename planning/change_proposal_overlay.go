package planning

import (
	"bytes"
	"slices"
	"strings"

	"github.com/KameronKales/planfi-cli/household"
)

var _ household.Writer = (*overlayReaderWriter)(nil)

type overlayEntry struct {
	parts   []string
	value   []byte
	deleted bool
}

// overlayReaderWriter implements household.Writer over a read-only base
// household.Reader using a copy-on-write in-memory map. Put and Delete never
// mutate the underlying store, while Get, Scan, and PrefixScan merge staged
// writes and tombstones with base records in exact lexicographical UTF-8
// key-part order matching household.Reader semantics.
type overlayReaderWriter struct {
	base        household.Reader
	collections map[string]map[string]overlayEntry
}

// newOverlayReaderWriter returns a copy-on-write household.Writer backed by
// base. Passing a nil base creates an empty in-memory overlay.
func newOverlayReaderWriter(base household.Reader) *overlayReaderWriter {
	return &overlayReaderWriter{
		base:        base,
		collections: make(map[string]map[string]overlayEntry),
	}
}

// overlayPartsKey encodes validated key parts into a collision-free map key.
// household.ValidateKey guarantees len(parts) >= 1 and no NUL bytes in parts.
func overlayPartsKey(parts []string) string {
	return strings.Join(parts, "\x00")
}

// Get returns an owned copy of the value for k from the overlay (or
// household.ErrNotFound if tombstoned in the overlay), falling back to base.
func (o *overlayReaderWriter) Get(k household.Key) ([]byte, error) {
	if err := household.ValidateKey(k); err != nil {
		return nil, err
	}
	if entries := o.collections[k.Collection]; entries != nil {
		if entry, ok := entries[overlayPartsKey(k.Parts)]; ok {
			if entry.deleted {
				return nil, household.ErrNotFound
			}
			return bytes.Clone(entry.value), nil
		}
	}
	if o.base == nil {
		return nil, household.ErrNotFound
	}
	raw, err := o.base.Get(k)
	if err != nil {
		return nil, err
	}
	return bytes.Clone(raw), nil
}

// Put stores an owned copy of k and value in the in-memory overlay without
// mutating base.
func (o *overlayReaderWriter) Put(k household.Key, value []byte) error {
	if err := household.ValidateKey(k); err != nil {
		return err
	}
	if o.collections == nil {
		o.collections = make(map[string]map[string]overlayEntry)
	}
	entries := o.collections[k.Collection]
	if entries == nil {
		entries = make(map[string]overlayEntry)
		o.collections[k.Collection] = entries
	}
	entries[overlayPartsKey(k.Parts)] = overlayEntry{
		parts:   slices.Clone(k.Parts),
		value:   bytes.Clone(value),
		deleted: false,
	}
	return nil
}

// Delete records an in-memory tombstone for k without mutating base. Deleting
// a missing key succeeds per the household.Writer contract.
func (o *overlayReaderWriter) Delete(k household.Key) error {
	if err := household.ValidateKey(k); err != nil {
		return err
	}
	if o.collections == nil {
		o.collections = make(map[string]map[string]overlayEntry)
	}
	entries := o.collections[k.Collection]
	if entries == nil {
		entries = make(map[string]overlayEntry)
		o.collections[k.Collection] = entries
	}
	entries[overlayPartsKey(k.Parts)] = overlayEntry{
		parts:   slices.Clone(k.Parts),
		deleted: true,
	}
	return nil
}

// Scan merges base records with overlay writes and tombstones for collection,
// honoring Prefix, After, Reverse, and Limit with exact lexicographical UTF-8
// key-part ordering. Returns an empty non-nil slice when no records match.
func (o *overlayReaderWriter) Scan(collection string, options household.ScanOptions) ([]household.Record, error) {
	if err := household.ValidateScan(collection, options); err != nil {
		return nil, err
	}
	var baseRows []household.Record
	if o.base != nil {
		// Omit Limit on the base scan so tombstones in the overlay cannot
		// prematurely truncate surviving base records before merging.
		baseOpts := household.ScanOptions{
			Prefix:  slices.Clone(options.Prefix),
			After:   slices.Clone(options.After),
			Reverse: options.Reverse,
		}
		var err error
		baseRows, err = o.base.Scan(collection, baseOpts)
		if err != nil {
			return nil, err
		}
	}

	entries := o.collections[collection]
	rows := make([]household.Record, 0, len(baseRows)+len(entries))
	for _, row := range baseRows {
		if entries != nil {
			if _, shadowed := entries[overlayPartsKey(row.Parts)]; shadowed {
				continue
			}
		}
		rows = append(rows, household.Record{
			Parts: slices.Clone(row.Parts),
			Value: bytes.Clone(row.Value),
		})
	}
	for _, entry := range entries {
		if entry.deleted || !overlayMatchesScan(entry.parts, options) {
			continue
		}
		rows = append(rows, household.Record{
			Parts: slices.Clone(entry.parts),
			Value: bytes.Clone(entry.value),
		})
	}
	slices.SortFunc(rows, func(a, b household.Record) int {
		cmp := slices.Compare(a.Parts, b.Parts)
		if options.Reverse {
			return -cmp
		}
		return cmp
	})
	if options.Limit > 0 && len(rows) > options.Limit {
		rows = rows[:options.Limit]
	}
	return rows, nil
}

// PrefixScan returns all records in collection whose leading key components
// match prefix, sorted in ascending lexicographical UTF-8 key-part order.
func (o *overlayReaderWriter) PrefixScan(collection string, prefix ...string) ([]household.Record, error) {
	return o.Scan(collection, household.ScanOptions{Prefix: prefix})
}

func overlayMatchesScan(parts []string, options household.ScanOptions) bool {
	if len(parts) < len(options.Prefix) || !slices.Equal(parts[:len(options.Prefix)], options.Prefix) {
		return false
	}
	if len(options.After) > 0 {
		cmp := slices.Compare(parts, options.After)
		if options.Reverse && cmp >= 0 || !options.Reverse && cmp <= 0 {
			return false
		}
	}
	return true
}
