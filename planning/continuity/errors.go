package continuity

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/KameronKales/planfi-cli/internal/storage"
	"github.com/KameronKales/planfi-cli/planning"
)

// ErrorCode enumerates the closed wire error codes for BundleReceipt/v1 and
// planning/continuity operations.
type ErrorCode string

const (
	// ErrorCodeInvalidInput indicates invalid caller parameters, secret
	// channels, or opt-in document embedding inputs.
	ErrorCodeInvalidInput ErrorCode = "invalid_input"
	// ErrorCodeAuthenticationFailed indicates a wrong passphrase or damaged
	// PLFIENC framing or authentication tag.
	ErrorCodeAuthenticationFailed ErrorCode = "authentication_failed"
	// ErrorCodeIncompatibleVersion indicates an unsupported bundle or schema
	// version or wrong encrypted artifact kind.
	ErrorCodeIncompatibleVersion ErrorCode = "incompatible_version"
	// ErrorCodeInvalidBundle indicates an authenticated bundle failed archive,
	// manifest, restore, or SQLite-vs-snapshot parity validation.
	ErrorCodeInvalidBundle ErrorCode = "invalid_bundle"
	// ErrorCodeLimitExceeded indicates a declared or streamed byte or member
	// limit governed by ADR-0006 was exceeded.
	ErrorCodeLimitExceeded ErrorCode = "limit_exceeded"
	// ErrorCodeAlreadyExists indicates the destination file, symlink, or
	// directory already exists and was left untouched.
	ErrorCodeAlreadyExists ErrorCode = "already_exists"
	// ErrorCodePrivatePublishUnavailable indicates the target filesystem or
	// platform cannot enforce owner-only permissions/ACLs or atomic no-replace
	// publication.
	ErrorCodePrivatePublishUnavailable ErrorCode = "private_publish_unavailable"
	// ErrorCodeCanceled indicates the operation context was canceled or
	// exceeded its deadline.
	ErrorCodeCanceled ErrorCode = "canceled"
	// ErrorCodeCommandFailed indicates another storage, I/O, or OS failure.
	ErrorCodeCommandFailed ErrorCode = "command_failed"
)

var allErrorCodes = []ErrorCode{
	ErrorCodeInvalidInput,
	ErrorCodeAuthenticationFailed,
	ErrorCodeIncompatibleVersion,
	ErrorCodeInvalidBundle,
	ErrorCodeLimitExceeded,
	ErrorCodeAlreadyExists,
	ErrorCodePrivatePublishUnavailable,
	ErrorCodeCanceled,
	ErrorCodeCommandFailed,
}

// AllErrorCodes returns a freshly allocated slice of all nine canonical
// ErrorCode values.
func AllErrorCodes() []ErrorCode {
	return slices.Clone(allErrorCodes)
}

// IsValid reports whether c is one of the nine canonical ErrorCode values.
func (c ErrorCode) IsValid() bool {
	switch c {
	case ErrorCodeInvalidInput,
		ErrorCodeAuthenticationFailed,
		ErrorCodeIncompatibleVersion,
		ErrorCodeInvalidBundle,
		ErrorCodeLimitExceeded,
		ErrorCodeAlreadyExists,
		ErrorCodePrivatePublishUnavailable,
		ErrorCodeCanceled,
		ErrorCodeCommandFailed:
		return true
	default:
		return false
	}
}

// String returns the canonical wire string for c.
func (c ErrorCode) String() string { return string(c) }

// Error is a typed, sanitized continuity bundle error. Message is always drawn
// from a closed set of static descriptions and never discloses filenames,
// paths, URIs, DSNs, passphrases, record IDs, or balances.
type Error struct {
	Code    ErrorCode `json:"code"`
	Message string    `json:"message"`
}

// Error implements error.
func (e *Error) Error() string {
	if e == nil {
		return ""
	}
	if e.Message == "" {
		return string(e.Code)
	}
	return fmt.Sprintf("%s: %s", e.Code, e.Message)
}

// Is supports errors.Is comparisons against typed *Error sentinels (by Code)
// and context.Canceled without exposing any unsanitized underlying error chain.
func (e *Error) Is(target error) bool {
	if e == nil {
		return false
	}
	if te, ok := target.(*Error); ok && te != nil {
		return e.Code == te.Code
	}
	if e.Code == ErrorCodeCanceled && target == context.Canceled {
		return true
	}
	return false
}

// CodeOf returns the enumerated ErrorCode for err, or ErrorCodeCommandFailed if
// err is non-nil and not a *Error. For a nil error it returns "".
func CodeOf(err error) ErrorCode {
	if err == nil {
		return ""
	}
	var ce *Error
	if errors.As(err, &ce) && ce != nil && ce.Code.IsValid() {
		return ce.Code
	}
	return ErrorCodeCommandFailed
}

func newError(code ErrorCode, msg string) *Error {
	return &Error{Code: code, Message: msg}
}

// classifyError converts any internal storage, planning, context, or OS error
// into a typed, sanitized *Error whose message never leaks paths, URIs, DSNs,
// passphrases, record IDs, or financial values.
func classifyError(err error, fallbackMsg string) error {
	if err == nil {
		return nil
	}
	var ce *Error
	if errors.As(err, &ce) && ce != nil && ce.Code.IsValid() {
		return ce
	}
	switch {
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return newError(ErrorCodeCanceled, "continuity bundle operation canceled")
	case errors.Is(err, storage.ErrBundleInvalidInput):
		return newError(ErrorCodeInvalidInput, "invalid continuity bundle input")
	case errors.Is(err, storage.ErrBundleAuthenticationFailed):
		return newError(ErrorCodeAuthenticationFailed, "continuity bundle authentication failed")
	case errors.Is(err, storage.ErrBundleIncompatibleVersion), errors.Is(err, storage.ErrUnsupportedSchemaVersion):
		return newError(ErrorCodeIncompatibleVersion, "incompatible continuity bundle or schema version")
	case errors.Is(err, storage.ErrBundleInvalid):
		return newError(ErrorCodeInvalidBundle, "continuity bundle failed integrity validation")
	case errors.Is(err, storage.ErrBundleLimitExceeded):
		return newError(ErrorCodeLimitExceeded, "continuity bundle size or member limit exceeded")
	case errors.Is(err, storage.ErrAlreadyExists):
		return newError(ErrorCodeAlreadyExists, "destination already exists")
	case errors.Is(err, storage.ErrPrivatePublishUnavailable):
		return newError(ErrorCodePrivatePublishUnavailable, "target filesystem does not support private atomic no-replace publication")
	case errors.Is(err, storage.ErrInsufficientDiskSpace):
		return newError(ErrorCodeCommandFailed, "insufficient available disk space for continuity bundle")
	case errors.Is(err, planning.ErrInvalidInput):
		return newError(ErrorCodeInvalidInput, "invalid continuity bundle input")
	default:
		if fallbackMsg == "" {
			fallbackMsg = "continuity bundle operation failed"
		}
		return newError(ErrorCodeCommandFailed, fallbackMsg)
	}
}
