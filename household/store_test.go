package household_test

import (
	"testing"

	"github.com/KameronKales/planfi-cli/household"
)

func TestStoreValidateKeyAndScan(t *testing.T) {
	validKeys := []household.Key{
		{Collection: "v1/quote", Parts: []string{"ACME"}},
		{Collection: "v1/review", Parts: []string{"base", "2026-01-01"}},
		{Collection: "contract", Parts: []string{""}},
		{Collection: "", Parts: []string{"", "ok"}},
	}
	for _, k := range validKeys {
		if err := household.ValidateKey(k); err != nil {
			t.Errorf("ValidateKey(%+v) unexpected error: %v", k, err)
		}
	}

	invalidKeys := []household.Key{
		{Collection: "v1/quote"},
		{Collection: "v1/quote", Parts: []string{}},
		{Collection: "v1/\x00quote", Parts: []string{"ACME"}},
		{Collection: "v1/quote", Parts: []string{"AC\x00ME"}},
		{Collection: "v1/review", Parts: []string{"base", "2026\x0001"}},
	}
	for _, k := range invalidKeys {
		if err := household.ValidateKey(k); err == nil {
			t.Errorf("ValidateKey(%+v) expected error, got nil", k)
		}
	}

	validScans := []struct {
		collection string
		opts       household.ScanOptions
	}{
		{"v1/quote", household.ScanOptions{}},
		{"v1/quote", household.ScanOptions{Prefix: []string{""}, After: []string{""}, Limit: 0}},
		{"v1/review", household.ScanOptions{Prefix: []string{"base"}, After: []string{"base", "2026-01-01"}, Reverse: true, Limit: 5}},
		{"", household.ScanOptions{Limit: 1}},
	}
	for _, tc := range validScans {
		if err := household.ValidateScan(tc.collection, tc.opts); err != nil {
			t.Errorf("ValidateScan(%q, %+v) unexpected error: %v", tc.collection, tc.opts, err)
		}
	}

	invalidScans := []struct {
		collection string
		opts       household.ScanOptions
	}{
		{"v1/quote", household.ScanOptions{Limit: -1}},
		{"v1/\x00quote", household.ScanOptions{}},
		{"v1/quote", household.ScanOptions{Prefix: []string{"a\x00b"}}},
		{"v1/review", household.ScanOptions{Prefix: []string{"base", "x\x00y"}}},
		{"v1/review", household.ScanOptions{After: []string{"base", "2026\x0001"}}},
	}
	for _, tc := range invalidScans {
		if err := household.ValidateScan(tc.collection, tc.opts); err == nil {
			t.Errorf("ValidateScan(%q, %+v) expected error, got nil", tc.collection, tc.opts)
		}
	}
}
