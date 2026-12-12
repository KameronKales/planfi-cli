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
		return errors.New("backup passphrase must not be empty")
	}
	if len(passphrase) > MaxPassphraseBytes {
		return fmt.Errorf("backup passphrase exceeds maximum length of %d bytes", MaxPassphraseBytes)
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

func encryptStream(ctx context.Context, src io.Reader, dst io.Writer, passphrase []byte, params cryptoParams) error {
	if err := validatePassphrase(passphrase); err != nil {
		return err
	}
	if err := validateCryptoParams(params); err != nil {
		return err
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
		return fmt.Errorf("generate backup salt: %w", err)
	}
	if _, err := io.ReadFull(rand.Reader, header[40:48]); err != nil {
		return fmt.Errorf("generate backup nonce prefix: %w", err)
	}

	if _, err := dst.Write(header[:]); err != nil {
		return fmt.Errorf("write encrypted backup header: %w", err)
	}

	key := argon2.IDKey(passphrase, header[24:40], params.time, params.memoryKiB, params.threads, 32)
	defer clear(key)
	block, err := aes.NewCipher(key)
	if err != nil {
		return err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return err
	}

	chunkSize := int(params.chunkSize)
	readBuf := make([]byte, chunkSize+1)
	defer clear(readBuf)
	ctBuf := make([]byte, 0, chunkSize+aead.Overhead())

	var frameHdr [encryptedFrameHeaderSize]byte
	var nonce [encryptedGCMNonceSize]byte
	copy(nonce[0:8], header[40:48])
	var aad [encryptedAADSize]byte
	copy(aad[0:encryptedHeaderSize], header[:])

	carry := 0
	var chunkIndex uint32
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		if chunkIndex == math.MaxUint32 {
			return errors.New("encrypted backup exceeds maximum chunk count")
		}
		n, readErr := io.ReadFull(src, readBuf[carry:])
		if readErr != nil && !errors.Is(readErr, io.EOF) && !errors.Is(readErr, io.ErrUnexpectedEOF) {
			return fmt.Errorf("read backup plaintext: %w", readErr)
		}
		total := carry + n

		var flags uint8
		var plain []byte
		if total > chunkSize {
			flags = chunkFlagIntermediate
			plain = readBuf[:chunkSize]
		} else {
			flags = chunkFlagFinal
			plain = readBuf[:total]
		}

		binary.BigEndian.PutUint32(nonce[8:12], chunkIndex)
		binary.BigEndian.PutUint32(aad[encryptedHeaderSize:encryptedHeaderSize+4], chunkIndex)
		aad[encryptedHeaderSize+4] = flags

		ct := aead.Seal(ctBuf[:0], nonce[:], plain, aad[:])
		binary.BigEndian.PutUint32(frameHdr[0:4], uint32(len(ct)))
		frameHdr[4] = flags

		if _, err := dst.Write(frameHdr[:]); err != nil {
			return fmt.Errorf("write encrypted chunk header: %w", err)
		}
		if _, err := dst.Write(ct); err != nil {
			return fmt.Errorf("write encrypted chunk: %w", err)
		}

		if flags == chunkFlagFinal {
			return nil
		}
		readBuf[0] = readBuf[chunkSize]
		carry = 1
		chunkIndex++
	}
}

func decryptStream(ctx context.Context, src io.Reader, dst io.Writer, passphrase []byte) error {
	if err := validatePassphrase(passphrase); err != nil {
		return err
	}

	var header [encryptedHeaderSize]byte
	n, err := io.ReadFull(src, header[:])
	if n < len(encryptedBackupMagic) || !bytes.Equal(header[:len(encryptedBackupMagic)], encryptedBackupMagic[:]) {
		if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
			return fmt.Errorf("read encrypted backup header: %w", err)
		}
		return errors.New("source file is not an encrypted PlanFi backup")
	}
	if err != nil {
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return errors.New("encrypted backup header is truncated")
		}
		return fmt.Errorf("read encrypted backup header: %w", err)
	}

	if header[7] != encryptedBackupVersion {
		return fmt.Errorf("unsupported encrypted backup version %d", header[7])
	}
	if header[8] != encryptedBackupKDFArgon2id {
		return fmt.Errorf("unsupported encrypted backup KDF %d", header[8])
	}
	if header[9] != encryptedBackupAEADAES256GCM {
		return fmt.Errorf("unsupported encrypted backup cipher %d", header[9])
	}
	if header[11] != 0x00 {
		return errors.New("unsupported encrypted backup header flags")
	}

	params := cryptoParams{
		threads:   header[10],
		time:      binary.BigEndian.Uint32(header[12:16]),
		memoryKiB: binary.BigEndian.Uint32(header[16:20]),
		chunkSize: binary.BigEndian.Uint32(header[20:24]),
	}
	if err := validateCryptoParams(params); err != nil {
		return err
	}

	key := argon2.IDKey(passphrase, header[24:40], params.time, params.memoryKiB, params.threads, 32)
	defer clear(key)
	block, err := aes.NewCipher(key)
	if err != nil {
		return err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return err
	}

	overhead := uint32(aead.Overhead())
	maxChunkCT := params.chunkSize + overhead
	ctBuf := make([]byte, maxChunkCT)
	ptBuf := make([]byte, 0, params.chunkSize)
	defer clear(ptBuf[:cap(ptBuf)])

	var frameHdr [encryptedFrameHeaderSize]byte
	var nonce [encryptedGCMNonceSize]byte
	copy(nonce[0:8], header[40:48])
	var aad [encryptedAADSize]byte
	copy(aad[0:encryptedHeaderSize], header[:])

	var chunkIndex uint32
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		if chunkIndex == math.MaxUint32 {
			return errors.New("encrypted backup exceeds maximum chunk count")
		}
		if _, err := io.ReadFull(src, frameHdr[:]); err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				return errors.New("encrypted backup is truncated")
			}
			return fmt.Errorf("read encrypted chunk header: %w", err)
		}

		ctLen := binary.BigEndian.Uint32(frameHdr[0:4])
		flags := frameHdr[4]
		if flags != chunkFlagIntermediate && flags != chunkFlagFinal {
			return fmt.Errorf("encrypted backup has invalid chunk flags 0x%02x", flags)
		}
		if ctLen < overhead || ctLen > maxChunkCT {
			return errors.New("encrypted backup has invalid chunk length")
		}
		if flags == chunkFlagIntermediate && ctLen != maxChunkCT {
			return errors.New("encrypted backup has short intermediate chunk")
		}

		if _, err := io.ReadFull(src, ctBuf[:ctLen]); err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				return errors.New("encrypted backup is truncated")
			}
			return fmt.Errorf("read encrypted chunk: %w", err)
		}

		binary.BigEndian.PutUint32(nonce[8:12], chunkIndex)
		binary.BigEndian.PutUint32(aad[encryptedHeaderSize:encryptedHeaderSize+4], chunkIndex)
		aad[encryptedHeaderSize+4] = flags

		pt, err := aead.Open(ptBuf[:0], nonce[:], ctBuf[:ctLen], aad[:])
		if err != nil {
			return errors.New("decrypt encrypted backup: authentication failed (wrong passphrase or corrupted file)")
		}
		if flags == chunkFlagIntermediate && uint32(len(pt)) != params.chunkSize {
			return errors.New("encrypted backup has invalid intermediate chunk plaintext length")
		}
		if flags == chunkFlagFinal && uint32(len(pt)) > params.chunkSize {
			return errors.New("encrypted backup has invalid final chunk plaintext length")
		}
		if len(pt) > 0 && dst != nil {
			if _, err := dst.Write(pt); err != nil {
				return fmt.Errorf("write restored backup: %w", err)
			}
		}

		if flags == chunkFlagFinal {
			var trailing [1]byte
			_, err := io.ReadFull(src, trailing[:])
			if errors.Is(err, io.EOF) {
				return nil
			}
			if err == nil {
				return errors.New("encrypted backup contains trailing bytes after final chunk")
			}
			return fmt.Errorf("verify encrypted backup end of file: %w", err)
		}
		chunkIndex++
	}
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
	return decryptStream(ctx, f, io.Discard, passphrase)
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

	dstFile, err := os.OpenFile(dstPath, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer dstFile.Close()

	if err := protectPrivateFile(dstFile, "restore"); err != nil {
		return fmt.Errorf("protect restored backup: %w", err)
	}
	if err := decryptStream(ctx, srcFile, dstFile, passphrase); err != nil {
		return err
	}
	if err := dstFile.Sync(); err != nil {
		return err
	}
	return dstFile.Close()
}
