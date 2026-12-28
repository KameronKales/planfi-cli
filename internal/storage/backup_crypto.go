package storage

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"database/sql"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/crypto/argon2"
)

const (
	// MaxPassphraseBytes is the maximum accepted passphrase length for encrypted backups.
	MaxPassphraseBytes = 4096

	encryptedBackupVersion       uint8 = 0x01
	encryptedBackupKDFArgon2id   uint8 = 0x01
	encryptedBackupAEADAES256GCM uint8 = 0x01

	encryptedHeaderSize      = 48
	encryptedSaltSize        = 16
	encryptedNoncePrefixSize = 8
	encryptedGCMNonceSize    = 12
	encryptedGCMTagSize      = 16
	encryptedFrameHeaderSize = 5
	encryptedAADSize         = encryptedHeaderSize + 4 + 1

	chunkFlagIntermediate uint8 = 0x00
	chunkFlagFinal        uint8 = 0x01

	defaultArgon2Threads   uint8  = 4
	defaultArgon2Time      uint32 = 3
	defaultArgon2MemoryKiB uint32 = 65536
	defaultChunkSize       uint32 = 65536

	minArgon2Threads   uint8  = 1
	maxArgon2Threads   uint8  = 32
	minArgon2Time      uint32 = 1
	maxArgon2Time      uint32 = 64
	minArgon2MemoryKiB uint32 = 1024
	maxArgon2MemoryKiB uint32 = 524288
	minChunkSize       uint32 = 4096
	maxChunkSize       uint32 = 4194304
)

var (
	encryptedBackupMagic = [7]byte{'P', 'L', 'F', 'I', 'E', 'N', 'C'}
	sqliteHeaderMagic    = [16]byte{'S', 'Q', 'L', 'i', 't', 'e', ' ', 'f', 'o', 'r', 'm', 'a', 't', ' ', '3', 0x00}
	bundleMagicPrefix    = [7]byte{'P', 'L', 'F', 'I', 'B', 'N', 'D'}
	bundleMagicV1        = [8]byte{'P', 'L', 'F', 'I', 'B', 'N', 'D', '1'}
	errEncryptedBackup   = errors.New("file is an encrypted PlanFi backup; use planfi data restore to decrypt and verify it")
)

type cryptoParams struct {
	threads   uint8
	time      uint32
	memoryKiB uint32
	chunkSize uint32
}

func defaultCryptoParams() cryptoParams {
	return cryptoParams{
		threads:   defaultArgon2Threads,
		time:      defaultArgon2Time,
		memoryKiB: defaultArgon2MemoryKiB,
		chunkSize: defaultChunkSize,
	}
}

func validateCryptoParams(p cryptoParams) error {
	if p.threads < minArgon2Threads || p.threads > maxArgon2Threads {
		return fmt.Errorf("encrypted backup Argon2id threads %d out of supported bounds [%d, %d]", p.threads, minArgon2Threads, maxArgon2Threads)
	}
	if p.time < minArgon2Time || p.time > maxArgon2Time {
		return fmt.Errorf("encrypted backup Argon2id time %d out of supported bounds [%d, %d]", p.time, minArgon2Time, maxArgon2Time)
	}
	if p.memoryKiB < minArgon2MemoryKiB || p.memoryKiB > maxArgon2MemoryKiB {
		return fmt.Errorf("encrypted backup Argon2id memory %d KiB out of supported bounds [%d, %d]", p.memoryKiB, minArgon2MemoryKiB, maxArgon2MemoryKiB)
	}
	if p.chunkSize < minChunkSize || p.chunkSize > maxChunkSize {
		return fmt.Errorf("encrypted backup chunk size %d out of supported bounds [%d, %d]", p.chunkSize, minChunkSize, maxChunkSize)
	}
	return nil
}

func validatePassphrase(passphrase []byte) error {
	if len(passphrase) == 0 {
		return fmt.Errorf("%w: backup passphrase must not be empty", ErrBundleInvalidInput)
	}
	if len(passphrase) > MaxPassphraseBytes {
		return fmt.Errorf("%w: backup passphrase exceeds maximum length of %d bytes", ErrBundleInvalidInput, MaxPassphraseBytes)
	}
	return nil
}

func hasEncryptedBackupMagic(path string) (bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer f.Close()
	var prefix [len(encryptedBackupMagic)]byte
	n, err := io.ReadFull(f, prefix[:])
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return false, err
	}
	return n == len(encryptedBackupMagic) && bytes.Equal(prefix[:], encryptedBackupMagic[:]), nil
}

type plfiencWriter struct {
	ctx               context.Context
	dst               io.Writer
	aead              cipher.AEAD
	key               []byte
	chunkSize         int
	maxPlaintextBytes int64
	totalPlaintext    int64
	buf               []byte
	ctBuf             []byte
	frameHdr          [encryptedFrameHeaderSize]byte
	nonce             [encryptedGCMNonceSize]byte
	aad               [encryptedAADSize]byte
	chunkIndex        uint32
	closed            bool
	failed            bool
}

func newPLFIENCWriter(ctx context.Context, dst io.Writer, passphrase []byte, params cryptoParams, maxPlaintextBytes int64) (*plfiencWriter, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := validatePassphrase(passphrase); err != nil {
		return nil, err
	}
	if err := validateCryptoParams(params); err != nil {
		return nil, err
	}

	var header [encryptedHeaderSize]byte
	copy(header[0:7], encryptedBackupMagic[:])
	header[7] = encryptedBackupVersion
	header[8] = encryptedBackupKDFArgon2id
	header[9] = encryptedBackupAEADAES256GCM
	header[10] = params.threads
	header[11] = 0x00
	binary.BigEndian.PutUint32(header[12:16], params.time)
	binary.BigEndian.PutUint32(header[16:20], params.memoryKiB)
	binary.BigEndian.PutUint32(header[20:24], params.chunkSize)
	if _, err := io.ReadFull(rand.Reader, header[24:40]); err != nil {
		return nil, fmt.Errorf("generate backup salt: %w", err)
	}
	if _, err := io.ReadFull(rand.Reader, header[40:48]); err != nil {
		return nil, fmt.Errorf("generate backup nonce prefix: %w", err)
	}

	if _, err := dst.Write(header[:]); err != nil {
		return nil, fmt.Errorf("write encrypted backup header: %w", err)
	}

	key := argon2.IDKey(passphrase, header[24:40], params.time, params.memoryKiB, params.threads, 32)
	block, err := aes.NewCipher(key)
	if err != nil {
		clear(key)
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		clear(key)
		return nil, err
	}

	chunkSize := int(params.chunkSize)
	w := &plfiencWriter{
		ctx:               ctx,
		dst:               dst,
		aead:              aead,
		key:               key,
		chunkSize:         chunkSize,
		maxPlaintextBytes: maxPlaintextBytes,
		buf:               make([]byte, 0, chunkSize+1),
		ctBuf:             make([]byte, 0, chunkSize+aead.Overhead()),
	}
	copy(w.nonce[0:8], header[40:48])
	copy(w.aad[0:encryptedHeaderSize], header[:])
	return w, nil
}

func (w *plfiencWriter) clearSecrets() {
	if w == nil {
		return
	}
	clear(w.key)
	clear(w.buf[:cap(w.buf)])
	w.buf = w.buf[:0]
}

func (w *plfiencWriter) sealAndWriteChunk(plain []byte, flags uint8) error {
	if w.chunkIndex == math.MaxUint32 {
		return errors.New("encrypted backup exceeds maximum chunk count")
	}
	binary.BigEndian.PutUint32(w.nonce[8:12], w.chunkIndex)
	binary.BigEndian.PutUint32(w.aad[encryptedHeaderSize:encryptedHeaderSize+4], w.chunkIndex)
	w.aad[encryptedHeaderSize+4] = flags

	ct := w.aead.Seal(w.ctBuf[:0], w.nonce[:], plain, w.aad[:])
	binary.BigEndian.PutUint32(w.frameHdr[0:4], uint32(len(ct)))
	w.frameHdr[4] = flags

	if _, err := w.dst.Write(w.frameHdr[:]); err != nil {
		return fmt.Errorf("write encrypted chunk header: %w", err)
	}
	if _, err := w.dst.Write(ct); err != nil {
		return fmt.Errorf("write encrypted chunk: %w", err)
	}
	if flags == chunkFlagIntermediate {
		w.chunkIndex++
	}
	return nil
}

func (w *plfiencWriter) Write(p []byte) (int, error) {
	if w.closed || w.failed {
		return 0, errors.New("encrypted writer is closed")
	}
	if err := w.ctx.Err(); err != nil {
		w.failed = true
		w.clearSecrets()
		return 0, err
	}
	if w.maxPlaintextBytes > 0 && int64(len(p)) > w.maxPlaintextBytes-w.totalPlaintext {
		w.failed = true
		w.clearSecrets()
		return 0, fmt.Errorf("%w: encrypted bundle plaintext exceeds maximum of %d bytes", ErrBundleLimitExceeded, w.maxPlaintextBytes)
	}

	written := 0
	for len(p) > 0 {
		if err := w.ctx.Err(); err != nil {
			w.failed = true
			w.clearSecrets()
			return written, err
		}
		avail := (w.chunkSize + 1) - len(w.buf)
		take := len(p)
		if take > avail {
			take = avail
		}
		w.buf = append(w.buf, p[:take]...)
		p = p[take:]
		written += take
		w.totalPlaintext += int64(take)

		if len(w.buf) > w.chunkSize {
			if err := w.sealAndWriteChunk(w.buf[:w.chunkSize], chunkFlagIntermediate); err != nil {
				w.failed = true
				w.clearSecrets()
				return written, err
			}
			carry := w.buf[w.chunkSize]
			clear(w.buf[:cap(w.buf)])
			w.buf = w.buf[:1]
			w.buf[0] = carry
		}
	}
	return written, nil
}

func (w *plfiencWriter) Close() error {
	if w.closed {
		return nil
	}
	defer w.clearSecrets()
	w.closed = true
	if w.failed {
		return errors.New("encrypted writer already failed")
	}
	if err := w.ctx.Err(); err != nil {
		return err
	}
	return w.sealAndWriteChunk(w.buf, chunkFlagFinal)
}

func encryptStream(ctx context.Context, src io.Reader, dst io.Writer, passphrase []byte, params cryptoParams) error {
	w, err := newPLFIENCWriter(ctx, dst, passphrase, params, 0)
	if err != nil {
		return err
	}
	defer w.clearSecrets()

	copyBuf := make([]byte, int(params.chunkSize))
	defer clear(copyBuf)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, readErr := src.Read(copyBuf)
		if n > 0 {
			if _, err := w.Write(copyBuf[:n]); err != nil {
				return err
			}
		}
		if errors.Is(readErr, io.EOF) {
			break
		}
		if readErr != nil {
			return fmt.Errorf("read backup plaintext: %w", readErr)
		}
	}
	return w.Close()
}

type decryptOptions struct {
	prefixLen         int
	inspectPrefix     func(prefix []byte) (strip int, err error)
	maxPlaintextBytes int64
}

type plfiencReader struct {
	ctx               context.Context
	src               io.Reader
	aead              cipher.AEAD
	key               []byte
	params            cryptoParams
	overhead          uint32
	maxChunkCT        uint32
	maxPlaintextBytes int64
	totalPlaintext    int64
	ctBuf             []byte
	ptBuf             []byte
	prefixBuf         []byte
	unread            []byte
	frameHdr          [encryptedFrameHeaderSize]byte
	nonce             [encryptedGCMNonceSize]byte
	aad               [encryptedAADSize]byte
	chunkIndex        uint32
	eof               bool
	err               error
	closed            bool
}

func newPLFIENCReader(ctx context.Context, src io.Reader, passphrase []byte, opts decryptOptions) (*plfiencReader, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := validatePassphrase(passphrase); err != nil {
		return nil, err
	}

	var header [encryptedHeaderSize]byte
	n, err := io.ReadFull(src, header[:])
	if n < len(encryptedBackupMagic) || !bytes.Equal(header[:len(encryptedBackupMagic)], encryptedBackupMagic[:]) {
		if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
			return nil, fmt.Errorf("read encrypted backup header: %w", err)
		}
		return nil, fmt.Errorf("%w: source file is not an encrypted PlanFi backup", ErrBundleAuthenticationFailed)
	}
	if err != nil {
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return nil, fmt.Errorf("%w: encrypted backup header is truncated", ErrBundleAuthenticationFailed)
		}
		return nil, fmt.Errorf("read encrypted backup header: %w", err)
	}

	if header[7] != encryptedBackupVersion {
		return nil, fmt.Errorf("%w: unsupported encrypted backup version %d", ErrBundleIncompatibleVersion, header[7])
	}
	if header[8] != encryptedBackupKDFArgon2id {
		return nil, fmt.Errorf("%w: unsupported encrypted backup KDF %d", ErrBundleIncompatibleVersion, header[8])
	}
	if header[9] != encryptedBackupAEADAES256GCM {
		return nil, fmt.Errorf("%w: unsupported encrypted backup cipher %d", ErrBundleIncompatibleVersion, header[9])
	}
	if header[11] != 0x00 {
		return nil, fmt.Errorf("%w: unsupported encrypted backup header flags", ErrBundleIncompatibleVersion)
	}

	params := cryptoParams{
		threads:   header[10],
		time:      binary.BigEndian.Uint32(header[12:16]),
		memoryKiB: binary.BigEndian.Uint32(header[16:20]),
		chunkSize: binary.BigEndian.Uint32(header[20:24]),
	}
	if err := validateCryptoParams(params); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBundleAuthenticationFailed, err)
	}

	key := argon2.IDKey(passphrase, header[24:40], params.time, params.memoryKiB, params.threads, 32)
	block, err := aes.NewCipher(key)
	if err != nil {
		clear(key)
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		clear(key)
		return nil, err
	}

	overhead := uint32(aead.Overhead())
	maxChunkCT := params.chunkSize + overhead
	r := &plfiencReader{
		ctx:               ctx,
		src:               src,
		aead:              aead,
		key:               key,
		params:            params,
		overhead:          overhead,
		maxChunkCT:        maxChunkCT,
		maxPlaintextBytes: opts.maxPlaintextBytes,
		ctBuf:             make([]byte, maxChunkCT),
		ptBuf:             make([]byte, 0, params.chunkSize),
	}
	copy(r.nonce[0:8], header[40:48])
	copy(r.aad[0:encryptedHeaderSize], header[:])

	if opts.inspectPrefix != nil {
		need := opts.prefixLen
		if need < 0 {
			need = 0
		}
		for !r.eof && len(r.prefixBuf) < need {
			pt, err := r.readNextChunk()
			if err != nil {
				r.Close()
				return nil, err
			}
			if len(r.prefixBuf) == 0 && (len(pt) >= need || r.eof) {
				strip, inspectErr := opts.inspectPrefix(pt)
				if inspectErr != nil {
					r.Close()
					return nil, inspectErr
				}
				if strip < 0 || strip > len(pt) {
					r.Close()
					return nil, fmt.Errorf("%w: invalid encrypted payload prefix", ErrBundleIncompatibleVersion)
				}
				r.unread = pt[strip:]
				return r, nil
			}
			r.prefixBuf = append(r.prefixBuf, pt...)
		}
		strip, inspectErr := opts.inspectPrefix(r.prefixBuf)
		if inspectErr != nil {
			r.Close()
			return nil, inspectErr
		}
		if strip < 0 || strip > len(r.prefixBuf) {
			r.Close()
			return nil, fmt.Errorf("%w: invalid encrypted payload prefix", ErrBundleIncompatibleVersion)
		}
		r.unread = r.prefixBuf[strip:]
	}
	return r, nil
}

func (r *plfiencReader) readNextChunk() ([]byte, error) {
	if err := r.ctx.Err(); err != nil {
		return nil, err
	}
	if r.chunkIndex == math.MaxUint32 {
		return nil, fmt.Errorf("%w: encrypted backup exceeds maximum chunk count", ErrBundleAuthenticationFailed)
	}
	if _, err := io.ReadFull(r.src, r.frameHdr[:]); err != nil {
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return nil, fmt.Errorf("%w: encrypted backup is truncated", ErrBundleAuthenticationFailed)
		}
		return nil, fmt.Errorf("read encrypted chunk header: %w", err)
	}

	ctLen := binary.BigEndian.Uint32(r.frameHdr[0:4])
	flags := r.frameHdr[4]
	if flags != chunkFlagIntermediate && flags != chunkFlagFinal {
		return nil, fmt.Errorf("%w: encrypted backup has invalid chunk flags 0x%02x", ErrBundleAuthenticationFailed, flags)
	}
	if ctLen < r.overhead || ctLen > r.maxChunkCT {
		return nil, fmt.Errorf("%w: encrypted backup has invalid chunk length", ErrBundleAuthenticationFailed)
	}
	if flags == chunkFlagIntermediate && ctLen != r.maxChunkCT {
		return nil, fmt.Errorf("%w: encrypted backup has short intermediate chunk", ErrBundleAuthenticationFailed)
	}

	if _, err := io.ReadFull(r.src, r.ctBuf[:ctLen]); err != nil {
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return nil, fmt.Errorf("%w: encrypted backup is truncated", ErrBundleAuthenticationFailed)
		}
		return nil, fmt.Errorf("read encrypted chunk: %w", err)
	}

	binary.BigEndian.PutUint32(r.nonce[8:12], r.chunkIndex)
	binary.BigEndian.PutUint32(r.aad[encryptedHeaderSize:encryptedHeaderSize+4], r.chunkIndex)
	r.aad[encryptedHeaderSize+4] = flags

	pt, err := r.aead.Open(r.ptBuf[:0], r.nonce[:], r.ctBuf[:ctLen], r.aad[:])
	if err != nil {
		return nil, fmt.Errorf("%w: decrypt encrypted backup: authentication failed (wrong passphrase or corrupted file)", ErrBundleAuthenticationFailed)
	}
	if flags == chunkFlagIntermediate && uint32(len(pt)) != r.params.chunkSize {
		return nil, fmt.Errorf("%w: encrypted backup has invalid intermediate chunk plaintext length", ErrBundleAuthenticationFailed)
	}
	if flags == chunkFlagFinal && uint32(len(pt)) > r.params.chunkSize {
		return nil, fmt.Errorf("%w: encrypted backup has invalid final chunk plaintext length", ErrBundleAuthenticationFailed)
	}
	if r.maxPlaintextBytes > 0 && int64(len(pt)) > r.maxPlaintextBytes-r.totalPlaintext {
		clear(pt)
		return nil, fmt.Errorf("%w: encrypted bundle plaintext exceeds maximum of %d bytes", ErrBundleLimitExceeded, r.maxPlaintextBytes)
	}
	r.totalPlaintext += int64(len(pt))

	if flags == chunkFlagFinal {
		var trailing [1]byte
		_, err := io.ReadFull(r.src, trailing[:])
		if errors.Is(err, io.EOF) {
			r.eof = true
			return pt, nil
		}
		clear(pt)
		if err == nil {
			return nil, fmt.Errorf("%w: encrypted backup contains trailing bytes after final chunk", ErrBundleAuthenticationFailed)
		}
		return nil, fmt.Errorf("verify encrypted backup end of file: %w", err)
	}
	r.chunkIndex++
	return pt, nil
}

func (r *plfiencReader) Read(p []byte) (int, error) {
	if r.err != nil {
		return 0, r.err
	}
	for len(r.unread) == 0 {
		if r.eof {
			r.clearSecrets()
			return 0, io.EOF
		}
		pt, err := r.readNextChunk()
		if err != nil {
			r.err = err
			r.clearSecrets()
			return 0, err
		}
		r.unread = pt
	}
	n := copy(p, r.unread)
	r.unread = r.unread[n:]
	if len(r.unread) == 0 && r.eof {
		r.clearSecrets()
	}
	return n, nil
}

func (r *plfiencReader) clearSecrets() {
	if r == nil {
		return
	}
	clear(r.key)
	clear(r.ptBuf[:cap(r.ptBuf)])
	clear(r.prefixBuf[:cap(r.prefixBuf)])
	r.unread = nil
}

func (r *plfiencReader) Close() error {
	if r == nil || r.closed {
		return nil
	}
	r.closed = true
	r.clearSecrets()
	return nil
}

func validateSQLiteInnerMagic(prefix []byte) (int, error) {
	if bytes.HasPrefix(prefix, bundleMagicPrefix[:]) {
		if len(prefix) >= len(bundleMagicV1) && bytes.Equal(prefix[:len(bundleMagicV1)], bundleMagicV1[:]) {
			return 0, fmt.Errorf("%w: encrypted file is a PlanFi continuity bundle, not a SQLite backup; use planfi packet verify-bundle", ErrBundleIncompatibleVersion)
		}
		return 0, fmt.Errorf("%w: encrypted file is an unsupported PlanFi bundle format, not a SQLite backup", ErrBundleIncompatibleVersion)
	}
	if len(prefix) < len(sqliteHeaderMagic) || !bytes.Equal(prefix[:len(sqliteHeaderMagic)], sqliteHeaderMagic[:]) {
		return 0, fmt.Errorf("%w: decrypted backup is not a SQLite database", ErrBundleIncompatibleVersion)
	}
	return 0, nil
}

func decryptStreamWithOptions(ctx context.Context, src io.Reader, dst io.Writer, passphrase []byte, opts decryptOptions) error {
	r, err := newPLFIENCReader(ctx, src, passphrase, opts)
	if err != nil {
		return err
	}
	defer r.Close()

	copyBuf := make([]byte, int(r.params.chunkSize))
	defer clear(copyBuf)
	for {
		n, readErr := r.Read(copyBuf)
		if n > 0 && dst != nil {
			if _, err := dst.Write(copyBuf[:n]); err != nil {
				return fmt.Errorf("write restored backup: %w", err)
			}
		}
		if errors.Is(readErr, io.EOF) {
			return nil
		}
		if readErr != nil {
			return readErr
		}
	}
}

func decryptStream(ctx context.Context, src io.Reader, dst io.Writer, passphrase []byte) error {
	return decryptStreamWithOptions(ctx, src, dst, passphrase, decryptOptions{})
}

func decryptSQLiteStream(ctx context.Context, src io.Reader, dst io.Writer, passphrase []byte) error {
	return decryptStreamWithOptions(ctx, src, dst, passphrase, decryptOptions{
		prefixLen:     len(sqliteHeaderMagic),
		inspectPrefix: validateSQLiteInnerMagic,
	})
}

// BackupEncrypted snapshots committed household data, verifies the SQLite
// snapshot, encrypts it using PLFIENC v1 (Argon2id + chunked AES-256-GCM),
// verifies the encrypted artifact, and atomically publishes it to destination.
func BackupEncrypted(ctx context.Context, source, destination string, passphrase []byte) (Verification, error) {
	return backupEncryptedWithParams(ctx, source, destination, passphrase, defaultCryptoParams())
}

func backupEncryptedWithParams(ctx context.Context, source, destination string, passphrase []byte, params cryptoParams) (Verification, error) {
	if !sqliteEnabled {
		return Verification{}, errNoSQLite
	}
	if Scheme(destination) != "" {
		return Verification{}, errors.New("backup requires a new local file; use data copy to move between stores")
	}
	if strings.TrimSpace(destination) == "" {
		return Verification{}, errors.New("backup destination path is required")
	}
	if err := validatePassphrase(passphrase); err != nil {
		return Verification{}, err
	}
	if err := validateCryptoParams(params); err != nil {
		return Verification{}, err
	}
	src, err := Path(source)
	if err != nil {
		return Verification{}, err
	}
	dest, err := filepath.Abs(destination)
	if err != nil {
		return Verification{}, err
	}
	if _, err = os.Lstat(dest); err == nil {
		return Verification{}, fmt.Errorf("backup destination exists: %s", dest)
	} else if !errors.Is(err, os.ErrNotExist) {
		return Verification{}, err
	}
	if Scheme(src) == "" {
		if err = Inspect(ctx, src, func(*sql.Tx, int) error { return nil }); err != nil {
			return Verification{}, err
		}
	}

	stage, err := os.MkdirTemp(filepath.Dir(dest), ".planfi-backup-*")
	if err != nil {
		return Verification{}, err
	}
	defer os.RemoveAll(stage)

	tmpPlain := filepath.Join(stage, "snapshot.sqlite")
	report, err := createVerifiedSnapshot(ctx, src, tmpPlain)
	if err != nil {
		return Verification{}, err
	}

	tmpEnc := filepath.Join(stage, "backup.plfienc")
	if err := encryptFile(ctx, tmpPlain, tmpEnc, passphrase, params); err != nil {
		return Verification{}, err
	}
	_ = os.Remove(tmpPlain)

	if err := verifyEncryptedFile(ctx, tmpEnc, passphrase); err != nil {
		return Verification{}, fmt.Errorf("verify encrypted backup: %w", err)
	}

	if err := os.Link(tmpEnc, dest); err != nil {
		return Verification{}, fmt.Errorf("publish backup: %w", err)
	}
	report.Path = dest
	report.Encrypted = true
	return report, nil
}

func encryptFile(ctx context.Context, srcPath, dstPath string, passphrase []byte, params cryptoParams) error {
	srcFile, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer srcFile.Close()

	dstFile, err := os.OpenFile(dstPath, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer dstFile.Close()

	if err := protectPrivateFile(dstFile, "backup"); err != nil {
		return fmt.Errorf("protect backup: %w", err)
	}
	if err := encryptStream(ctx, srcFile, dstFile, passphrase, params); err != nil {
		return err
	}
	if err := dstFile.Sync(); err != nil {
		return err
	}
	return dstFile.Close()
}

func verifyEncryptedFile(ctx context.Context, path string, passphrase []byte) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return decryptSQLiteStream(ctx, f, io.Discard, passphrase)
}

// RestoreEncrypted decrypts a PLFIENC v1 encrypted backup into a private
// staging file, runs full PlanFi SQLite verification, and atomically publishes
// the restored SQLite database to destination without overwriting existing files.
func RestoreEncrypted(ctx context.Context, source, destination string, passphrase []byte) (Verification, error) {
	if !sqliteEnabled {
		return Verification{}, errNoSQLite
	}
	if Scheme(source) != "" {
		return Verification{}, errors.New("restore requires a local encrypted backup file")
	}
	if Scheme(destination) != "" {
		return Verification{}, errors.New("restore requires a new local SQLite file; restore locally then use planfi data copy to move to another store")
	}
	if strings.TrimSpace(source) == "" {
		return Verification{}, errors.New("restore source path is required")
	}
	if strings.TrimSpace(destination) == "" {
		return Verification{}, errors.New("restore destination path is required")
	}
	if err := validatePassphrase(passphrase); err != nil {
		return Verification{}, err
	}
	src, err := filepath.Abs(source)
	if err != nil {
		return Verification{}, err
	}
	dest, err := filepath.Abs(destination)
	if err != nil {
		return Verification{}, err
	}
	if _, err = os.Lstat(dest); err == nil {
		return Verification{}, fmt.Errorf("restore destination exists: %s", dest)
	} else if !errors.Is(err, os.ErrNotExist) {
		return Verification{}, err
	}

	info, err := os.Stat(src)
	if err != nil {
		return Verification{}, fmt.Errorf("open encrypted backup: %w", err)
	}
	if !info.Mode().IsRegular() || info.Size() == 0 {
		return Verification{}, errors.New("source file is not an encrypted PlanFi backup")
	}
	encrypted, err := hasEncryptedBackupMagic(src)
	if err != nil {
		return Verification{}, fmt.Errorf("read encrypted backup: %w", err)
	}
	if !encrypted {
		return Verification{}, errors.New("source file is not an encrypted PlanFi backup")
	}

	stage, err := os.MkdirTemp(filepath.Dir(dest), ".planfi-restore-*")
	if err != nil {
		return Verification{}, err
	}
	defer os.RemoveAll(stage)

	tmpSQLite := filepath.Join(stage, "restored.sqlite")
	if err := decryptFile(ctx, src, tmpSQLite, passphrase); err != nil {
		return Verification{}, err
	}

	report, err := Verify(ctx, tmpSQLite)
	if err != nil {
		return Verification{}, fmt.Errorf("verify restored backup: %w", err)
	}
	if err := os.Link(tmpSQLite, dest); err != nil {
		return Verification{}, fmt.Errorf("publish restored backup: %w", err)
	}
	report.Path = dest
	return report, nil
}

func decryptFile(ctx context.Context, srcPath, dstPath string, passphrase []byte) error {
	srcFile, err := os.Open(srcPath)
	if err != nil {
		return fmt.Errorf("open encrypted backup: %w", err)
	}
	defer srcFile.Close()

	// Authenticate and verify SQLite inner magic in memory before creating or
	// writing a single byte to any destination file.
	r, err := newPLFIENCReader(ctx, srcFile, passphrase, decryptOptions{
		prefixLen:     len(sqliteHeaderMagic),
		inspectPrefix: validateSQLiteInnerMagic,
	})
	if err != nil {
		return err
	}
	defer r.Close()

	dstFile, err := os.OpenFile(dstPath, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer dstFile.Close()

	if err := protectPrivateFile(dstFile, "restore"); err != nil {
		return fmt.Errorf("protect restored backup: %w", err)
	}
	copyBuf := make([]byte, int(r.params.chunkSize))
	defer clear(copyBuf)
	for {
		n, readErr := r.Read(copyBuf)
		if n > 0 {
			if _, err := dstFile.Write(copyBuf[:n]); err != nil {
				return fmt.Errorf("write restored backup: %w", err)
			}
		}
		if errors.Is(readErr, io.EOF) {
			break
		}
		if readErr != nil {
			return readErr
		}
	}
	if err := dstFile.Sync(); err != nil {
		return err
	}
	return dstFile.Close()
}
