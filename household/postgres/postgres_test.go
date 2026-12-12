package postgres

import (
	"testing"

	"github.com/KameronKales/planfi-cli/household"
)

func TestStorePostgresClientSideKeyValidation(t *testing.T) {
	r := records{ctx: t.Context(), scope: "default"}

	invalidKeys := []household.Key{
		{Collection: "contract\x00bad", Parts: []string{"a", "10"}},
		{Collection: "contract", Parts: []string{"a\x00b", "10"}},
		{Collection: "contract", Parts: []string{"a", "10\x00"}},
		{Collection: "contract"},
	}
	for _, k := range invalidKeys {
		if _, err := r.Get(k); err == nil {
			t.Errorf("Get(%+v) expected error, got nil", k)
		}
		if err := r.Put(k, []byte("val")); err == nil {
			t.Errorf("Put(%+v) expected error, got nil", k)
		}
		if err := r.Delete(k); err == nil {
			t.Errorf("Delete(%+v) expected error, got nil", k)
		}
	}

	invalidScans := []struct {
		collection string
		opts       household.ScanOptions
	}{
		{"contract\x00bad", household.ScanOptions{}},
		{"contract", household.ScanOptions{Prefix: []string{"a\x00b"}}},
		{"contract", household.ScanOptions{After: []string{"a", "10\x00"}}},
		{"contract", household.ScanOptions{Limit: -1}},
	}
	for _, tc := range invalidScans {
		if _, err := r.Scan(tc.collection, tc.opts); err == nil {
			t.Errorf("Scan(%q, %+v) expected error, got nil", tc.collection, tc.opts)
		}
	}
}
