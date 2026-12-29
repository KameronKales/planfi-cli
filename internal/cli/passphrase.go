package cli

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/KameronKales/planfi-cli/internal/storage"
)

// BackupPassphraseEnvVar is the default fallback environment variable read when
// no explicit passphrase channel flag is supplied.
const BackupPassphraseEnvVar = "PLANFI_BACKUP_PASSPHRASE"

// MaxBackupPassphraseBytes is the maximum accepted passphrase length in bytes.
const MaxBackupPassphraseBytes = storage.MaxPassphraseBytes

var (
	// ErrPassphraseConflict indicates more than one passphrase channel was supplied.
	ErrPassphraseConflict = errors.New("supply at most one of -passphrase-file, -passphrase-env, or -passphrase-stdin")
	// ErrPassphraseRequired indicates no passphrase channel or fallback env var was supplied.
	ErrPassphraseRequired = errors.New("backup passphrase required: provide -passphrase-stdin, -passphrase-file, -passphrase-env, or set PLANFI_BACKUP_PASSPHRASE")
	// ErrPassphraseEmpty indicates the selected passphrase channel yielded zero bytes.
	ErrPassphraseEmpty = errors.New("backup passphrase must not be empty")
	// ErrPassphraseTooLong indicates the passphrase exceeded MaxBackupPassphraseBytes.
	ErrPassphraseTooLong = errors.New("backup passphrase exceeds maximum length")
	// ErrPassphraseChannel indicates an invalid or unreadable passphrase channel.
	ErrPassphraseChannel = errors.New("invalid passphrase channel")
)

type passphraseError struct {
	sentinel error
	msg      string
	cause    error
}

func (e *passphraseError) Error() string { return e.msg }

func (e *passphraseError) Unwrap() []error {
	if e.cause != nil {
		return []error{e.sentinel, e.cause}
	}
	return []error{e.sentinel}
}

// PassphraseOptions configures reading a backup or continuity bundle passphrase
// from one explicit channel (-passphrase-file, -passphrase-env, -passphrase-stdin)
// or the PLANFI_BACKUP_PASSPHRASE environment fallback. A literal -passphrase
// CLI flag is intentionally never supported.
type PassphraseOptions struct {
	HasFile  bool
	File     string
	HasEnv   bool
	Env      string
	UseStdin bool
}

// ReadBackupPassphrase reads a passphrase of 1..MaxBackupPassphraseBytes bytes
// from the configured channel. Callers must clear the returned slice via
// clear(pass) once finished.
func ReadBackupPassphrase(opts PassphraseOptions, in io.Reader) ([]byte, error) {
	sources := 0
	if opts.HasFile {
		sources++
	}
	if opts.HasEnv {
		sources++
	}
	if opts.UseStdin {
		sources++
	}
	if sources > 1 {
		return nil, ErrPassphraseConflict
	}

	const maxRead = MaxBackupPassphraseBytes + 3

	var raw []byte
	var pass []byte
	switch {
	case opts.HasFile:
		if strings.TrimSpace(opts.File) == "" {
			return nil, &passphraseError{
				sentinel: ErrPassphraseChannel,
				msg:      "-passphrase-file requires a file path",
			}
		}
		preInfo, err := os.Stat(opts.File)
		if err != nil {
			return nil, &passphraseError{
				sentinel: ErrPassphraseChannel,
				msg:      fmt.Sprintf("read passphrase file: %v", err),
				cause:    err,
			}
		}
		if !preInfo.Mode().IsRegular() {
			return nil, &passphraseError{
				sentinel: ErrPassphraseChannel,
				msg:      "passphrase file must be a regular file",
			}
		}
		f, err := openPassphraseFileNonBlocking(opts.File)
		if err != nil {
			return nil, &passphraseError{
				sentinel: ErrPassphraseChannel,
				msg:      fmt.Sprintf("read passphrase file: %v", err),
				cause:    err,
			}
		}
		defer f.Close()
		info, err := f.Stat()
		if err != nil {
			return nil, &passphraseError{
				sentinel: ErrPassphraseChannel,
				msg:      fmt.Sprintf("read passphrase file: %v", err),
				cause:    err,
			}
		}
		if !info.Mode().IsRegular() {
			return nil, &passphraseError{
				sentinel: ErrPassphraseChannel,
				msg:      "passphrase file must be a regular file",
			}
		}
		raw, err = io.ReadAll(io.LimitReader(f, maxRead))
		if err != nil {
			clear(raw)
			return nil, &passphraseError{
				sentinel: ErrPassphraseChannel,
				msg:      fmt.Sprintf("read passphrase file: %v", err),
				cause:    err,
			}
		}
		pass = stripSingleTrailingNewline(raw)
	case opts.HasEnv:
		if opts.Env == "" {
			return nil, &passphraseError{
				sentinel: ErrPassphraseChannel,
				msg:      "-passphrase-env requires an environment variable name",
			}
		}
		val, ok := os.LookupEnv(opts.Env)
		if !ok || val == "" {
			return nil, &passphraseError{
				sentinel: ErrPassphraseChannel,
				msg:      fmt.Sprintf("passphrase environment variable %s is unset or empty", opts.Env),
			}
		}
		raw = []byte(val)
		pass = raw
	case opts.UseStdin:
		if in == nil {
			return nil, ErrInput
		}
		var err error
		raw, err = readSingleLine(in, maxRead)
		if err != nil {
			clear(raw)
			return nil, &passphraseError{
				sentinel: ErrPassphraseChannel,
				msg:      fmt.Sprintf("read passphrase from stdin: %v", err),
				cause:    err,
			}
		}
		pass = stripSingleTrailingNewline(raw)
	default:
		val := os.Getenv(BackupPassphraseEnvVar)
		if val == "" {
			return nil, ErrPassphraseRequired
		}
		raw = []byte(val)
		pass = raw
	}

	if len(pass) == 0 {
		clear(raw)
		return nil, ErrPassphraseEmpty
	}
	if len(pass) > MaxBackupPassphraseBytes {
		clear(raw)
		return nil, &passphraseError{
			sentinel: ErrPassphraseTooLong,
			msg:      fmt.Sprintf("backup passphrase exceeds maximum length of %d bytes", MaxBackupPassphraseBytes),
		}
	}
	return pass, nil
}

func stripSingleTrailingNewline(raw []byte) []byte {
	if bytes.HasSuffix(raw, []byte("\r\n")) {
		return raw[:len(raw)-2]
	}
	if bytes.HasSuffix(raw, []byte("\n")) {
		return raw[:len(raw)-1]
	}
	return raw
}

func readSingleLine(r io.Reader, limit int) ([]byte, error) {
	var out []byte
	var b [1]byte
	for len(out) < limit {
		n, err := r.Read(b[:])
		if n > 0 {
			out = append(out, b[0])
			if b[0] == '\n' {
				return out, nil
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				return out, nil
			}
			return out, err
		}
	}
	return out, nil
}
