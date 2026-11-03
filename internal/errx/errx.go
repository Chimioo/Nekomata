package errx

import (
	"errors"
	"fmt"
)

// Kind enumerates machine-readable error categories.
// See Plan 00 S3.2 and 01 S9.
type Kind string

const (
	KindAuth            Kind = "auth"
	KindScope           Kind = "scope"
	KindNotFound        Kind = "not_found"
	KindConflict        Kind = "conflict"
	KindRateLimited     Kind = "rate_limited"
	KindProvider        Kind = "provider"
	KindInvalidConfig   Kind = "invalid_config"
	KindInternal        Kind = "internal"
	KindContextOverflow Kind = "context_overflow"
	KindOverloaded      Kind = "overloaded"
	KindContentFilter   Kind = "content_filter"
	KindNetwork         Kind = "network"
	KindCancelled       Kind = "cancelled"
)

// Error is the canonical Core error. It supports errors.Is/As via Kind.
type Error struct {
	Kind       Kind
	Msg        string
	Err        error
	Retryable  bool
	Details    map[string]any
	RetryAfter *int64
}

func (e *Error) Error() string {
	if e.Err != nil {
		return fmt.Sprintf("%s: %s: %v", e.Kind, e.Msg, e.Err)
	}
	return fmt.Sprintf("%s: %s", e.Kind, e.Msg)
}

func (e *Error) Unwrap() error { return e.Err }

// Is reports whether target carries the same Kind.
func (e *Error) Is(target error) bool {
	t, ok := target.(*Error)
	if !ok {
		return false
	}
	return e.Kind == t.Kind
}

// As support is automatic via errors.As; this helper extracts Kind.
func GetKind(err error) Kind {
	var e *Error
	if errors.As(err, &e) {
		return e.Kind
	}
	return KindInternal
}

// Constructors.
func New(kind Kind, msg string) *Error {
	return &Error{Kind: kind, Msg: msg, Retryable: defaultRetryable(kind)}
}

func Wrap(kind Kind, msg string, err error) *Error {
	return &Error{Kind: kind, Msg: msg, Err: err, Retryable: defaultRetryable(kind)}
}

func Auth(msg string) *Error            { return New(KindAuth, msg) }
func Scope(msg string) *Error           { return New(KindScope, msg) }
func NotFound(msg string) *Error        { return New(KindNotFound, msg) }
func Conflict(msg string) *Error        { return New(KindConflict, msg) }
func RateLimited(msg string) *Error     { return New(KindRateLimited, msg) }
func Provider(msg string) *Error        { return New(KindProvider, msg) }
func InvalidConfig(msg string) *Error   { return New(KindInvalidConfig, msg) }
func Internal(msg string) *Error        { return New(KindInternal, msg) }
func Cancelled(msg string) *Error       { return New(KindCancelled, msg) }
func ContextOverflow(msg string) *Error { return New(KindContextOverflow, msg) }
func Overloaded(msg string) *Error      { return New(KindOverloaded, msg) }
func ContentFilter(msg string) *Error   { return New(KindContentFilter, msg) }
func Network(msg string) *Error         { return New(KindNetwork, msg) }

func defaultRetryable(k Kind) bool {
	switch k {
	case KindRateLimited, KindOverloaded, KindNetwork, KindProvider, KindInternal:
		return true
	case KindCancelled:
		return false
	default:
		return false
	}
}

// NMPMapping is the JSON-RPC wire mapping for an error.
// See Plan 01 S9.
type NMPMapping struct {
	Code      int
	DataKind  string
	Retryable bool
}

func (e *Error) NMP() NMPMapping {
	switch e.Kind {
	case KindAuth:
		return NMPMapping{Code: -32001, DataKind: "auth", Retryable: false}
	case KindScope:
		return NMPMapping{Code: -32002, DataKind: "scope", Retryable: false}
	case KindNotFound:
		return NMPMapping{Code: -32003, DataKind: "not_found", Retryable: false}
	case KindConflict:
		return NMPMapping{Code: -32004, DataKind: "conflict", Retryable: false}
	case KindRateLimited:
		return NMPMapping{Code: -32005, DataKind: "rate_limited", Retryable: true}
	case KindProvider:
		return NMPMapping{Code: -32006, DataKind: "provider", Retryable: e.Retryable}
	case KindContextOverflow:
		return NMPMapping{Code: -32006, DataKind: "provider", Retryable: false}
	case KindOverloaded:
		return NMPMapping{Code: -32006, DataKind: "provider", Retryable: true}
	case KindNetwork:
		return NMPMapping{Code: -32006, DataKind: "provider", Retryable: true}
	case KindContentFilter:
		return NMPMapping{Code: -32006, DataKind: "provider", Retryable: false}
	case KindInvalidConfig:
		return NMPMapping{Code: -32007, DataKind: "invalid_config", Retryable: false}
	case KindCancelled:
		// -32000唯一retryable:false例外
		return NMPMapping{Code: -32000, DataKind: "internal", Retryable: false}
	default:
		r := e.Retryable
		if e.Kind == KindInternal {
			r = true
		}
		return NMPMapping{Code: -32000, DataKind: "internal", Retryable: r}
	}
}
