package storage

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
)

const (
	tarBlockSize     = 512
	tarMaxOctalSize  = int64(1)<<33 - 1 // 11 octal digits (8 GiB - 1)
	tarRegularFile   = '0'
	tarModePrivateRW = 0o600
)

var (
	tarUSTARMagic   = [6]byte{'u', 's', 't', 'a', 'r', 0x00}
	tarUSTARVersion = [2]byte{'0', '0'}
	tarZeroBlock    [tarBlockSize]byte
)

// BundleArchiveEntry represents one regular file member to write into a
// deterministic restricted USTAR continuity bundle archive.
type BundleArchiveEntry struct {
	Path string
	Size int64
	Body io.Reader
}

func tarPaddingLen(size int64) int {
	rem := int(size % tarBlockSize)
	if rem == 0 {
		return 0
	}
	return tarBlockSize - rem
}

func tarMemberBlockSpan(size int64) (int64, bool) {
	if size < 0 {
		return 0, false
	}
	pad := int64(tarPaddingLen(size))
	if size > math.MaxInt64-tarBlockSize-pad {
		return 0, false
	}
	return tarBlockSize + size + pad, true
}

func encodeUSTARHeader(name string, size int64) ([tarBlockSize]byte, error) {
	var hdr [tarBlockSize]byte
	if err := validatePortableArchivePath(name); err != nil {
		return hdr, err
	}
	if size < 0 || size > tarMaxOctalSize {
		return hdr, fmt.Errorf("%w: archive member size out of USTAR bounds", ErrBundleInvalid)
	}
	copy(hdr[0:100], name)
	copy(hdr[100:108], "0000600\x00")
	copy(hdr[108:116], "0000000\x00")
	copy(hdr[116:124], "0000000\x00")
	copy(hdr[124:136], fmt.Sprintf("%011o\x00", size))
	copy(hdr[136:148], "00000000000\x00")
	copy(hdr[148:156], "        ")
	hdr[156] = tarRegularFile
	// linkname [157:257] remains zero
	copy(hdr[257:263], tarUSTARMagic[:])
	copy(hdr[263:265], tarUSTARVersion[:])
	// uname [265:297] and gname [297:329] remain zero
	copy(hdr[329:337], "0000000\x00")
	copy(hdr[337:345], "0000000\x00")
	// prefix [345:500] and trailing padding [500:512] remain zero

	var sum uint32
	for _, b := range hdr {
		sum += uint32(b)
	}
	copy(hdr[148:156], fmt.Sprintf("%06o\x00 ", sum))
	return hdr, nil
}

func isAllZero(b []byte) bool {
	for _, v := range b {
		if v != 0 {
			return false
		}
	}
	return true
}

func parseStrictOctalField(field []byte, allowAllZero bool) (int64, error) {
	if len(field) == 0 {
		return 0, fmt.Errorf("%w: empty USTAR octal field", ErrBundleInvalid)
	}
	if field[0]&0x80 != 0 {
		return 0, fmt.Errorf("%w: GNU base-256 numeric extension is not permitted", ErrBundleInvalid)
	}
	if allowAllZero && isAllZero(field) {
		return 0, nil
	}
	i := 0
	for i < len(field) && field[i] == ' ' {
		i++
	}
	start := i
	var val int64
	for i < len(field) && field[i] >= '0' && field[i] <= '7' {
		val = (val << 3) | int64(field[i]-'0')
		i++
	}
	if i == start {
		return 0, fmt.Errorf("%w: invalid USTAR octal field", ErrBundleInvalid)
	}
	seenNUL := false
	for ; i < len(field); i++ {
		c := field[i]
		if seenNUL {
			// Allow a single trailing space immediately after NUL (checksum format "%06o\x00 "),
			// otherwise require NUL padding.
			if c != 0 && !(c == ' ' && i == len(field)-1) {
				return 0, fmt.Errorf("%w: nonzero trailing bytes in USTAR octal field", ErrBundleInvalid)
			}
			continue
		}
		if c == 0 {
			seenNUL = true
			continue
		}
		if c == ' ' {
			continue
		}
		return 0, fmt.Errorf("%w: invalid terminator in USTAR octal field", ErrBundleInvalid)
	}
	return val, nil
}

func decodeUSTARHeader(hdr [tarBlockSize]byte) (string, int64, error) {
	if !bytes.Equal(hdr[257:263], tarUSTARMagic[:]) || !bytes.Equal(hdr[263:265], tarUSTARVersion[:]) {
		return "", 0, fmt.Errorf("%w: archive member does not use strict USTAR header", ErrBundleInvalid)
	}
	if hdr[156] != tarRegularFile {
		return "", 0, fmt.Errorf("%w: archive member must be a regular file", ErrBundleInvalid)
	}
	if !isAllZero(hdr[157:257]) {
		return "", 0, fmt.Errorf("%w: archive member must not specify a linkname", ErrBundleInvalid)
	}
	if !isAllZero(hdr[265:329]) {
		return "", 0, fmt.Errorf("%w: archive member must have empty uname/gname", ErrBundleInvalid)
	}
	if !isAllZero(hdr[345:500]) {
		return "", 0, fmt.Errorf("%w: archive member must not use USTAR prefix splitting", ErrBundleInvalid)
	}
	if !isAllZero(hdr[500:512]) {
		return "", 0, fmt.Errorf("%w: archive header contains nonzero padding", ErrBundleInvalid)
	}

	wantChecksum, err := parseStrictOctalField(hdr[148:156], false)
	if err != nil {
		return "", 0, fmt.Errorf("%w: invalid USTAR header checksum", ErrBundleInvalid)
	}
	var gotChecksum int64
	for i := 0; i < tarBlockSize; i++ {
		if i >= 148 && i < 156 {
			gotChecksum += ' '
		} else {
			gotChecksum += int64(hdr[i])
		}
	}
	if gotChecksum != wantChecksum {
		return "", 0, fmt.Errorf("%w: USTAR header checksum mismatch", ErrBundleInvalid)
	}

	mode, err := parseStrictOctalField(hdr[100:108], false)
	if err != nil || mode != tarModePrivateRW {
		return "", 0, fmt.Errorf("%w: archive member mode must be 0600", ErrBundleInvalid)
	}
	uid, err := parseStrictOctalField(hdr[108:116], false)
	if err != nil || uid != 0 {
		return "", 0, fmt.Errorf("%w: archive member uid must be zero", ErrBundleInvalid)
	}
	gid, err := parseStrictOctalField(hdr[116:124], false)
	if err != nil || gid != 0 {
		return "", 0, fmt.Errorf("%w: archive member gid must be zero", ErrBundleInvalid)
	}
	size, err := parseStrictOctalField(hdr[124:136], false)
	if err != nil || size < 0 {
		return "", 0, fmt.Errorf("%w: invalid archive member size", ErrBundleInvalid)
	}
	mtime, err := parseStrictOctalField(hdr[136:148], false)
	if err != nil || mtime != 0 {
		return "", 0, fmt.Errorf("%w: archive member mtime must be zero", ErrBundleInvalid)
	}
	devMajor, err := parseStrictOctalField(hdr[329:337], true)
	if err != nil || devMajor != 0 {
		return "", 0, fmt.Errorf("%w: archive member devmajor must be zero", ErrBundleInvalid)
	}
	devMinor, err := parseStrictOctalField(hdr[337:345], true)
	if err != nil || devMinor != 0 {
		return "", 0, fmt.Errorf("%w: archive member devminor must be zero", ErrBundleInvalid)
	}

	nameField := hdr[0:100]
	nulIdx := bytes.IndexByte(nameField, 0)
	if nulIdx < 0 {
		nulIdx = len(nameField)
	} else if !isAllZero(nameField[nulIdx:]) {
		return "", 0, fmt.Errorf("%w: archive member name contains nonzero bytes after NUL", ErrBundleInvalid)
	}
	name := string(nameField[:nulIdx])
	if err := validatePortableArchivePath(name); err != nil {
		return "", 0, err
	}
	return name, size, nil
}

// WriteBundleArchive validates manifestRaw against opts and matches entries to
// the declared manifest descriptors before writing a deterministic restricted
// uncompressed USTAR archive with bundle-manifest.json first, followed by
// entries in strictly ascending ASCII path order, terminated by exactly two
// 512-byte zero blocks. Each entry's streamed bytes are hashed and checked
// against its declared SHA-256 before returning nil.
func WriteBundleArchive(ctx context.Context, w io.Writer, manifestRaw []byte, opts BundleManifestOptions, entries []BundleArchiveEntry) error {
	return writeBundleArchiveWithLimits(ctx, w, manifestRaw, opts, entries, defaultBundleLimits())
}

func validateBundleWritePlan(manifestRaw []byte, opts BundleManifestOptions, entries []BundleArchiveEntry, limits bundleLimits) (BundleManifest, error) {
	if len(manifestRaw) == 0 {
		return BundleManifest{}, fmt.Errorf("%w: bundle manifest is empty", ErrBundleInvalid)
	}
	if int64(len(manifestRaw)) > limits.maxManifestBytes {
		return BundleManifest{}, fmt.Errorf("%w: bundle manifest exceeds maximum size of %d bytes", ErrBundleLimitExceeded, limits.maxManifestBytes)
	}
	if 1+len(entries) > limits.maxMembers {
		return BundleManifest{}, fmt.Errorf("%w: bundle member count %d exceeds maximum of %d", ErrBundleLimitExceeded, 1+len(entries), limits.maxMembers)
	}

	manifest, err := decodeBundleManifestWithLimits(manifestRaw, opts, limits)
	if err != nil {
		return BundleManifest{}, err
	}

	artByPath := make(map[string]BundleArtifact, len(manifest.Artifacts))
	for _, a := range manifest.Artifacts {
		artByPath[a.Path] = a
	}

	maxArchiveBytes := limits.maxPlaintextBytes - int64(len(bundleMagicV1))
	var written int64 = 2 * tarBlockSize // reserve two zero-block trailer
	manifestSpan, ok := tarMemberBlockSpan(int64(len(manifestRaw)))
	if !ok || manifestSpan > maxArchiveBytes-written {
		return BundleManifest{}, fmt.Errorf("%w: bundle archive exceeds maximum plaintext size of %d bytes", ErrBundleLimitExceeded, limits.maxPlaintextBytes)
	}
	written += manifestSpan

	for i, e := range entries {
		if err := validatePortableArchivePath(e.Path); err != nil {
			return BundleManifest{}, err
		}
		if e.Path == BundleManifestPath {
			return BundleManifest{}, fmt.Errorf("%w: duplicate bundle-manifest.json entry", ErrBundleInvalid)
		}
		if i > 0 && !(entries[i-1].Path < e.Path) {
			return BundleManifest{}, fmt.Errorf("%w: archive entries must be in strictly ascending ASCII path order", ErrBundleInvalid)
		}
		if e.Size <= 0 || e.Body == nil {
			return BundleManifest{}, fmt.Errorf("%w: invalid archive entry", ErrBundleInvalid)
		}
		if art, declared := artByPath[e.Path]; declared {
			maxKindBytes, ok := limits.maxBytesForKind(art.Kind)
			if !ok {
				return BundleManifest{}, fmt.Errorf("%w: unsupported bundle artifact kind", ErrBundleInvalid)
			}
			if e.Size > maxKindBytes {
				return BundleManifest{}, fmt.Errorf("%w: archive entry exceeds maximum size for kind %s", ErrBundleLimitExceeded, art.Kind)
			}
		}
		span, ok := tarMemberBlockSpan(e.Size)
		if !ok || span > maxArchiveBytes-written {
			return BundleManifest{}, fmt.Errorf("%w: bundle archive exceeds maximum plaintext size of %d bytes", ErrBundleLimitExceeded, limits.maxPlaintextBytes)
		}
		written += span
	}

	if len(entries) != len(manifest.Artifacts) {
		return BundleManifest{}, fmt.Errorf("%w: archive entries do not match declared manifest artifacts", ErrBundleInvalid)
	}
	for i, e := range entries {
		art := manifest.Artifacts[i]
		if e.Path != art.Path {
			return BundleManifest{}, fmt.Errorf("%w: archive entry does not match manifest declaration", ErrBundleInvalid)
		}
		if e.Size != art.ByteLength {
			return BundleManifest{}, fmt.Errorf("%w: archive entry size does not match manifest byteLength", ErrBundleInvalid)
		}
	}
	return manifest, nil
}

func writeBundleArchiveWithLimits(ctx context.Context, w io.Writer, manifestRaw []byte, opts BundleManifestOptions, entries []BundleArchiveEntry, limits bundleLimits) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if w == nil {
		return fmt.Errorf("%w: archive writer is required", ErrBundleInvalidInput)
	}
	manifest, err := validateBundleWritePlan(manifestRaw, opts, entries, limits)
	if err != nil {
		return err
	}
	return writeValidatedBundleArchive(ctx, w, manifest, manifestRaw, entries)
}

func writeValidatedBundleArchive(ctx context.Context, w io.Writer, manifest BundleManifest, manifestRaw []byte, entries []BundleArchiveEntry) error {
	if err := writeUSTARMember(ctx, w, BundleManifestPath, int64(len(manifestRaw)), bytes.NewReader(manifestRaw), ""); err != nil {
		return err
	}
	for i, e := range entries {
		if err := writeUSTARMember(ctx, w, e.Path, e.Size, e.Body, manifest.Artifacts[i].SHA256); err != nil {
			return err
		}
	}
	if _, err := w.Write(tarZeroBlock[:]); err != nil {
		return fmt.Errorf("write archive trailer block 1: %w", err)
	}
	if _, err := w.Write(tarZeroBlock[:]); err != nil {
		return fmt.Errorf("write archive trailer block 2: %w", err)
	}
	return nil
}

func writeUSTARMember(ctx context.Context, w io.Writer, name string, size int64, body io.Reader, expectedSHA256 string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	hdr, err := encodeUSTARHeader(name, size)
	if err != nil {
		return err
	}
	if _, err := w.Write(hdr[:]); err != nil {
		return fmt.Errorf("write archive header: %w", err)
	}
	var hasher io.Writer
	var sumHash = sha256.New()
	if expectedSHA256 != "" {
		hasher = sumHash
	}
	if size > 0 {
		buf := make([]byte, 32*1024)
		defer clear(buf)
		var remaining = size
		for remaining > 0 {
			if err := ctx.Err(); err != nil {
				return err
			}
			chunk := buf
			if int64(len(chunk)) > remaining {
				chunk = chunk[:remaining]
			}
			n, readErr := body.Read(chunk)
			if n > 0 {
				if hasher != nil {
					_, _ = hasher.Write(chunk[:n])
				}
				if _, err := w.Write(chunk[:n]); err != nil {
					return fmt.Errorf("write archive member body: %w", err)
				}
				remaining -= int64(n)
			}
			if errors.Is(readErr, io.EOF) {
				if remaining > 0 {
					return fmt.Errorf("%w: archive member body shorter than declared size", ErrBundleInvalid)
				}
				break
			}
			if readErr != nil {
				return fmt.Errorf("read archive member body: %w", readErr)
			}
		}
	}
	var extra [1]byte
	n, extraErr := body.Read(extra[:])
	clear(extra[:])
	if n > 0 || (extraErr != nil && !errors.Is(extraErr, io.EOF)) {
		if n > 0 {
			return fmt.Errorf("%w: archive member body longer than declared size", ErrBundleInvalid)
		}
		return fmt.Errorf("verify archive member body end: %w", extraErr)
	}
	if expectedSHA256 != "" {
		gotHex := hex.EncodeToString(sumHash.Sum(nil))
		if subtle.ConstantTimeCompare([]byte(gotHex), []byte(expectedSHA256)) != 1 {
			return fmt.Errorf("%w: archive member sha256 does not match manifest declaration", ErrBundleInvalid)
		}
	}
	if pad := tarPaddingLen(size); pad > 0 {
		if _, err := w.Write(tarZeroBlock[:pad]); err != nil {
			return fmt.Errorf("write archive member padding: %w", err)
		}
	}
	return nil
}

// ReadBundleArchive streams and strictly verifies a restricted uncompressed
// USTAR archive (manifest first, ascending ASCII members, exact manifest
// membership and SHA-256 verification, zero padding, and exact two-zero-block
// EOF trailer). When onMember is non-nil, each verified artifact's byte stream
// is delivered in ascending path order; callers must not publish staged output
// until ReadBundleArchive returns nil.
func ReadBundleArchive(ctx context.Context, r io.Reader, opts BundleManifestOptions, onMember func(art BundleArtifact, body io.Reader) error) (BundleManifest, []byte, error) {
	return readBundleArchiveWithLimits(ctx, r, opts, onMember, defaultBundleLimits())
}

func readBundleArchiveWithLimits(ctx context.Context, r io.Reader, opts BundleManifestOptions, onMember func(art BundleArtifact, body io.Reader) error, limits bundleLimits) (BundleManifest, []byte, error) {
	if err := ctx.Err(); err != nil {
		return BundleManifest{}, nil, err
	}
	if r == nil {
		return BundleManifest{}, nil, fmt.Errorf("%w: archive reader is required", ErrBundleInvalidInput)
	}

	maxArchiveBytes := limits.maxPlaintextBytes - int64(len(bundleMagicV1))
	var archiveBytesRead int64
	readExact := func(buf []byte) error {
		if int64(len(buf)) > maxArchiveBytes-archiveBytesRead {
			return fmt.Errorf("%w: bundle archive exceeds maximum plaintext size of %d bytes", ErrBundleLimitExceeded, limits.maxPlaintextBytes)
		}
		n, err := io.ReadFull(r, buf)
		archiveBytesRead += int64(n)
		if err != nil {
			if isBundleSentinelError(err) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				return err
			}
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				return fmt.Errorf("%w: archive is truncated", ErrBundleInvalid)
			}
			return err
		}
		return nil
	}

	// Member 0 MUST be bundle-manifest.json.
	var hdr [tarBlockSize]byte
	if err := readExact(hdr[:]); err != nil {
		return BundleManifest{}, nil, err
	}
	if isAllZero(hdr[:]) {
		return BundleManifest{}, nil, fmt.Errorf("%w: archive is missing bundle-manifest.json", ErrBundleInvalid)
	}
	firstName, manifestSize, err := decodeUSTARHeader(hdr)
	if err != nil {
		return BundleManifest{}, nil, err
	}
	if firstName != BundleManifestPath {
		return BundleManifest{}, nil, fmt.Errorf("%w: first archive member must be bundle-manifest.json", ErrBundleInvalid)
	}
	if manifestSize <= 0 {
		return BundleManifest{}, nil, fmt.Errorf("%w: bundle-manifest.json must not be empty", ErrBundleInvalid)
	}
	if manifestSize > limits.maxManifestBytes {
		return BundleManifest{}, nil, fmt.Errorf("%w: bundle-manifest.json exceeds maximum size of %d bytes", ErrBundleLimitExceeded, limits.maxManifestBytes)
	}
	manifestPad := tarPaddingLen(manifestSize)
	if manifestSize+int64(manifestPad)+2*tarBlockSize > maxArchiveBytes-archiveBytesRead {
		return BundleManifest{}, nil, fmt.Errorf("%w: bundle archive exceeds maximum plaintext size of %d bytes", ErrBundleLimitExceeded, limits.maxPlaintextBytes)
	}
	manifestRaw := make([]byte, manifestSize)
	if err := readExact(manifestRaw); err != nil {
		clear(manifestRaw)
		return BundleManifest{}, nil, err
	}
	if manifestPad > 0 {
		var padBuf [tarBlockSize]byte
		if err := readExact(padBuf[:manifestPad]); err != nil {
			clear(manifestRaw)
			return BundleManifest{}, nil, err
		}
		if !isAllZero(padBuf[:manifestPad]) {
			clear(manifestRaw)
			return BundleManifest{}, nil, fmt.Errorf("%w: bundle-manifest.json contains nonzero padding", ErrBundleInvalid)
		}
	}

	manifest, err := decodeBundleManifestWithLimits(manifestRaw, opts, limits)
	if err != nil {
		clear(manifestRaw)
		return BundleManifest{}, nil, err
	}

	var (
		memberCount = 1
		artifactIdx = 0
		prevName    string
	)
	for {
		if err := ctx.Err(); err != nil {
			clear(manifestRaw)
			return BundleManifest{}, nil, err
		}
		if err := readExact(hdr[:]); err != nil {
			clear(manifestRaw)
			return BundleManifest{}, nil, err
		}
		if isAllZero(hdr[:]) {
			// Require exact second 512-byte zero block followed immediately by EOF.
			var zeroBlock2 [tarBlockSize]byte
			if err := readExact(zeroBlock2[:]); err != nil {
				clear(manifestRaw)
				return BundleManifest{}, nil, err
			}
			if !isAllZero(zeroBlock2[:]) {
				clear(manifestRaw)
				return BundleManifest{}, nil, fmt.Errorf("%w: archive end-of-archive zero block is corrupted", ErrBundleInvalid)
			}
			var extra [1]byte
			n, extraErr := io.ReadFull(r, extra[:])
			if n > 0 {
				clear(manifestRaw)
				return BundleManifest{}, nil, fmt.Errorf("%w: archive contains trailing bytes after end-of-archive blocks", ErrBundleInvalid)
			}
			if extraErr != nil && !errors.Is(extraErr, io.EOF) {
				clear(manifestRaw)
				return BundleManifest{}, nil, extraErr
			}
			break
		}

		memberCount++
		if memberCount > limits.maxMembers {
			clear(manifestRaw)
			return BundleManifest{}, nil, fmt.Errorf("%w: bundle member count exceeds maximum of %d", ErrBundleLimitExceeded, limits.maxMembers)
		}

		name, size, err := decodeUSTARHeader(hdr)
		if err != nil {
			clear(manifestRaw)
			return BundleManifest{}, nil, err
		}
		if name == BundleManifestPath {
			clear(manifestRaw)
			return BundleManifest{}, nil, fmt.Errorf("%w: duplicate bundle-manifest.json archive member", ErrBundleInvalid)
		}
		if artifactIdx > 0 && !(prevName < name) {
			clear(manifestRaw)
			return BundleManifest{}, nil, fmt.Errorf("%w: archive members must be in strictly ascending ASCII order without duplicates", ErrBundleInvalid)
		}
		prevName = name

		if artifactIdx >= len(manifest.Artifacts) {
			clear(manifestRaw)
			return BundleManifest{}, nil, fmt.Errorf("%w: archive contains unlisted member", ErrBundleInvalid)
		}
		art := manifest.Artifacts[artifactIdx]
		artifactIdx++
		if name != art.Path {
			clear(manifestRaw)
			return BundleManifest{}, nil, fmt.Errorf("%w: archive member does not match manifest declaration", ErrBundleInvalid)
		}
		maxKindBytes, ok := limits.maxBytesForKind(art.Kind)
		if !ok {
			clear(manifestRaw)
			return BundleManifest{}, nil, fmt.Errorf("%w: unsupported bundle artifact kind", ErrBundleInvalid)
		}
		if size > maxKindBytes {
			clear(manifestRaw)
			return BundleManifest{}, nil, fmt.Errorf("%w: archive member exceeds maximum size for kind %s", ErrBundleLimitExceeded, art.Kind)
		}
		if size != art.ByteLength {
			clear(manifestRaw)
			return BundleManifest{}, nil, fmt.Errorf("%w: archive member size does not match manifest byteLength", ErrBundleInvalid)
		}
		pad := tarPaddingLen(size)
		if size+int64(pad)+2*tarBlockSize > maxArchiveBytes-archiveBytesRead {
			clear(manifestRaw)
			return BundleManifest{}, nil, fmt.Errorf("%w: bundle archive exceeds maximum plaintext size of %d bytes", ErrBundleLimitExceeded, limits.maxPlaintextBytes)
		}

		hasher := sha256.New()
		memberReader := &boundedMemberReader{
			ctx:       ctx,
			r:         r,
			remaining: size,
			hasher:    hasher,
		}
		if onMember != nil {
			if err := onMember(art, memberReader); err != nil {
				clear(manifestRaw)
				return BundleManifest{}, nil, err
			}
		}
		if memberReader.remaining > 0 {
			drainBuf := make([]byte, 32*1024)
			_, drainErr := io.CopyBuffer(io.Discard, memberReader, drainBuf)
			clear(drainBuf)
			if drainErr != nil {
				clear(manifestRaw)
				return BundleManifest{}, nil, drainErr
			}
		}
		archiveBytesRead += memberReader.readBytes
		if memberReader.readBytes != size {
			clear(manifestRaw)
			return BundleManifest{}, nil, fmt.Errorf("%w: archive member truncated", ErrBundleInvalid)
		}

		if pad > 0 {
			var padBuf [tarBlockSize]byte
			if err := readExact(padBuf[:pad]); err != nil {
				clear(manifestRaw)
				return BundleManifest{}, nil, err
			}
			if !isAllZero(padBuf[:pad]) {
				clear(manifestRaw)
				return BundleManifest{}, nil, fmt.Errorf("%w: archive member contains nonzero padding", ErrBundleInvalid)
			}
		}

		gotHex := hex.EncodeToString(hasher.Sum(nil))
		if subtle.ConstantTimeCompare([]byte(gotHex), []byte(art.SHA256)) != 1 {
			clear(manifestRaw)
			return BundleManifest{}, nil, fmt.Errorf("%w: archive member sha256 mismatch", ErrBundleInvalid)
		}
	}

	if artifactIdx != len(manifest.Artifacts) {
		clear(manifestRaw)
		return BundleManifest{}, nil, fmt.Errorf("%w: archive missing declared manifest member", ErrBundleInvalid)
	}
	return manifest, manifestRaw, nil
}

type boundedMemberReader struct {
	ctx       context.Context
	r         io.Reader
	remaining int64
	readBytes int64
	hasher    io.Writer
}

func (m *boundedMemberReader) Read(p []byte) (int, error) {
	if m.remaining <= 0 {
		return 0, io.EOF
	}
	if err := m.ctx.Err(); err != nil {
		return 0, err
	}
	if int64(len(p)) > m.remaining {
		p = p[:m.remaining]
	}
	n, err := m.r.Read(p)
	if n > 0 {
		m.remaining -= int64(n)
		m.readBytes += int64(n)
		_, _ = m.hasher.Write(p[:n])
	}
	if errors.Is(err, io.EOF) && m.remaining > 0 {
		return n, fmt.Errorf("%w: archive member is truncated", ErrBundleInvalid)
	}
	if err != nil && !errors.Is(err, io.EOF) {
		return n, err
	}
	return n, nil
}
