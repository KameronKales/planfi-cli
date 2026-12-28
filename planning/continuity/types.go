// Package continuity exports, verifies, and extracts encrypted
// FamilyContinuityBundle/v1 offline household recovery bundles.
package continuity

import (
	"github.com/KameronKales/planfi-cli/internal/storage"
	"github.com/KameronKales/planfi-cli/planning"
)

// FormatV1 identifies the FamilyContinuityBundle/v1 contract.
const FormatV1 = storage.BundleFormatV1

// PortableRestoreStatus reports the verification status of the portable
// HouseholdSnapshot/v1 member in a BundleReceipt/v1 receipt.
type PortableRestoreStatus string

const (
	// PortableRestoreVerified indicates household-snapshot.json was verified.
	PortableRestoreVerified PortableRestoreStatus = "verified"
)

// SQLiteCheckStatus reports the verification status of the optional
// household.sqlite member in a BundleReceipt/v1 receipt.
type SQLiteCheckStatus string

const (
	// SQLiteCheckVerified indicates household.sqlite is present and passed
	// full SQLite verification.
	SQLiteCheckVerified SQLiteCheckStatus = "verified"
	// SQLiteCheckUnsupported indicates household.sqlite is present, but the
	// reader was built with -tags planfi_nosqlite and could not verify it.
	SQLiteCheckUnsupported SQLiteCheckStatus = "unsupported"
	// SQLiteCheckOmitted indicates the bundle is portable-only and contains no
	// household.sqlite member.
	SQLiteCheckOmitted SQLiteCheckStatus = "omitted"
)

// ExportRequest configures a single-commit encrypted FamilyContinuityBundle/v1
// export. Both Source and Destination must be supplied explicitly; empty
// strings never fall back to PLANFI_DB or a default household path.
type ExportRequest struct {
	// Source is an explicit local SQLite file path or registered household
	// store URL (for example memory://... or postgres://...).
	Source string
	// Destination is an explicit local path for the new encrypted bundle file.
	// Export fails closed with ErrorCodeAlreadyExists if Destination exists.
	Destination string
	// AsOf is an optional civil date YYYY-MM-DD used for dated C8 packets and
	// dated DocumentRef indexing. When empty, the current civil date is used.
	AsOf string
	// DocumentRoot is the explicitly trusted local directory root required when
	// EmbedDocumentIDs is non-empty.
	DocumentRoot string
	// EmbedDocumentIDs selects active local PDF DocumentRef IDs to read from
	// DocumentRoot, verify against recorded SHA-256, and embed into the bundle.
	// When empty, all active local PDF DocumentRefs are indexed reference_only
	// with zero filesystem opens.
	EmbedDocumentIDs []string
}

// Receipt is the sanitized BundleReceipt/v1 result returned by Export, Verify,
// and Extract. It intentionally excludes filenames, paths, URIs, DSNs,
// passphrases, record IDs, and financial balances.
type Receipt struct {
	Format          string                `json:"format"`
	AsOf            string                `json:"asOf"`
	Encrypted       bool                  `json:"encrypted"`
	PortableRestore PortableRestoreStatus `json:"portableRestore"`
	SQLiteCheck     SQLiteCheckStatus     `json:"sqliteCheck"`
}

func bundleManifestOpts() storage.BundleManifestOptions {
	return storage.BundleManifestOptions{
		ValidPacketKind: func(s string) bool {
			return planning.PacketKind(s).IsValid()
		},
		ValidViewScope: func(s string) bool {
			return planning.ViewScope(s).IsValid()
		},
		RequireFamilyBaseline: true,
	}
}
