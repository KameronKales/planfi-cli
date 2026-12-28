package storage

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
)

// Typed continuity bundle error sentinels for deterministic classification by
// planning/continuity without coupling callers to error message text.
var (
	// ErrBundleInvalidInput indicates invalid caller parameters (e.g. empty or oversized passphrase).
	ErrBundleInvalidInput = errors.New("invalid bundle input")
	// ErrBundleAuthenticationFailed indicates wrong passphrase or damaged PLFIENC framing/authentication.
	ErrBundleAuthenticationFailed = errors.New("bundle authentication failed")
	// ErrBundleIncompatibleVersion indicates wrong encrypted artifact kind or unsupported bundle/envelope version.
	ErrBundleIncompatibleVersion = errors.New("incompatible bundle version or artifact kind")
	// ErrBundleInvalid indicates an authenticated bundle failed archive, manifest, or integrity validation.
	ErrBundleInvalid = errors.New("invalid continuity bundle")
	// ErrBundleLimitExceeded indicates a declared or streamed byte/member bound was exceeded.
	ErrBundleLimitExceeded = errors.New("bundle limit exceeded")
)

func isBundleSentinelError(err error) bool {
	return errors.Is(err, ErrBundleInvalidInput) ||
		errors.Is(err, ErrBundleAuthenticationFailed) ||
		errors.Is(err, ErrBundleIncompatibleVersion) ||
		errors.Is(err, ErrBundleInvalid) ||
		errors.Is(err, ErrBundleLimitExceeded)
}

func validateBundleInnerMagic(prefix []byte) (int, error) {
	if len(prefix) >= len(bundleMagicV1) && bytes.Equal(prefix[:len(bundleMagicV1)], bundleMagicV1[:]) {
		return len(bundleMagicV1), nil
	}
	if bytes.HasPrefix(prefix, bundleMagicPrefix[:]) {
		return 0, fmt.Errorf("%w: unsupported PlanFi continuity bundle version", ErrBundleIncompatibleVersion)
	}
	if bytes.HasPrefix(prefix, sqliteHeaderMagic[:]) || (len(prefix) >= 8 && bytes.Equal(prefix[:8], sqliteHeaderMagic[:8])) {
		return 0, fmt.Errorf("%w: encrypted file is a SQLite backup, not a PlanFi continuity bundle; use planfi data restore", ErrBundleIncompatibleVersion)
	}
	return 0, fmt.Errorf("%w: encrypted file is not a PlanFi continuity bundle", ErrBundleIncompatibleVersion)
}

// EncryptBundleStream writes a PLFIENC v1 encrypted stream whose authenticated
// plaintext starts with PLFIBND1 followed immediately by a deterministic
// restricted uncompressed USTAR archive within ADR-0006 streaming bounds.
// Before writing any encrypted bytes or reading entry bodies, manifestRaw and
// entries are strictly validated against opts and ADR-0006 bounds, and each
// member's SHA-256 is verified while streaming before closing the stream.
// The caller's passphrase slice is borrowed read-only and never mutated; all
// derived keys and plaintext buffers are zeroed via clear(...) before return.
func EncryptBundleStream(ctx context.Context, dst io.Writer, passphrase []byte, manifestRaw []byte, opts BundleManifestOptions, entries []BundleArchiveEntry) error {
	return encryptBundleStreamWithParams(ctx, dst, passphrase, manifestRaw, opts, entries, defaultCryptoParams(), defaultBundleLimits())
}

func encryptBundleStreamWithParams(ctx context.Context, dst io.Writer, passphrase []byte, manifestRaw []byte, opts BundleManifestOptions, entries []BundleArchiveEntry, params cryptoParams, limits bundleLimits) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if dst == nil {
		return fmt.Errorf("%w: bundle output writer is required", ErrBundleInvalidInput)
	}
	// Make a private copy of passphrase for defense-in-depth and zero it before return.
	passCopy := append([]byte(nil), passphrase...)
	defer clear(passCopy)

	if err := validatePassphrase(passCopy); err != nil {
		return err
	}
	if err := validateCryptoParams(params); err != nil {
		return err
	}
	manifest, err := validateBundleWritePlan(manifestRaw, opts, entries, limits)
	if err != nil {
		return err
	}

	enc, err := newPLFIENCWriter(ctx, dst, passCopy, params, limits.maxPlaintextBytes)
	if err != nil {
		return err
	}
	defer enc.clearSecrets()

	if _, err := enc.Write(bundleMagicV1[:]); err != nil {
		return err
	}
	if err := writeValidatedBundleArchive(ctx, enc, manifest, manifestRaw, entries); err != nil {
		return err
	}
	return enc.Close()
}

// DecryptBundleStream authenticates a PLFIENC v1 stream, verifies the inner
// PLFIBND1 discriminator in memory before writing any plaintext to dst,
// strips the 8-byte PLFIBND1 magic, enforces MaxBundlePlaintextBytes (including
// the 8-byte magic) while streaming, and authenticates through EOF.
func DecryptBundleStream(ctx context.Context, src io.Reader, dst io.Writer, passphrase []byte) error {
	return decryptBundleStreamWithLimits(ctx, src, dst, passphrase, defaultBundleLimits())
}

func decryptBundleStreamWithLimits(ctx context.Context, src io.Reader, dst io.Writer, passphrase []byte, limits bundleLimits) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if src == nil {
		return fmt.Errorf("%w: bundle input reader is required", ErrBundleInvalidInput)
	}
	passCopy := append([]byte(nil), passphrase...)
	defer clear(passCopy)

	return decryptStreamWithOptions(ctx, src, dst, passCopy, decryptOptions{
		prefixLen:         len(sqliteHeaderMagic),
		inspectPrefix:     validateBundleInnerMagic,
		maxPlaintextBytes: limits.maxPlaintextBytes,
	})
}

// DecryptAndReadBundle authenticates a PLFIENC v1 + PLFIBND1 stream in memory,
// strictly parses and validates the USTAR archive and FamilyContinuityBundle/v1
// manifest within all ADR-0006 byte/member limits, delivers each verified
// artifact stream to onMember (if non-nil), and verifies PLFIENC authentication
// through EOF before returning nil.
func DecryptAndReadBundle(ctx context.Context, src io.Reader, passphrase []byte, opts BundleManifestOptions, onMember func(art BundleArtifact, body io.Reader) error) (BundleManifest, []byte, error) {
	return decryptAndReadBundleWithLimits(ctx, src, passphrase, opts, onMember, defaultBundleLimits())
}

func decryptAndReadBundleWithLimits(ctx context.Context, src io.Reader, passphrase []byte, opts BundleManifestOptions, onMember func(art BundleArtifact, body io.Reader) error, limits bundleLimits) (BundleManifest, []byte, error) {
	if err := ctx.Err(); err != nil {
		return BundleManifest{}, nil, err
	}
	if src == nil {
		return BundleManifest{}, nil, fmt.Errorf("%w: bundle input reader is required", ErrBundleInvalidInput)
	}
	passCopy := append([]byte(nil), passphrase...)
	defer clear(passCopy)

	dec, err := newPLFIENCReader(ctx, src, passCopy, decryptOptions{
		prefixLen:         len(sqliteHeaderMagic),
		inspectPrefix:     validateBundleInnerMagic,
		maxPlaintextBytes: limits.maxPlaintextBytes,
	})
	if err != nil {
		return BundleManifest{}, nil, err
	}
	defer dec.Close()

	return readBundleArchiveWithLimits(ctx, dec, opts, onMember, limits)
}
