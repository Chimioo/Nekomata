package api

// NMP error codes (see Plan 01 S9). api has zero internal deps; this table
// mirrors internal/errx mapping and is enforced by tests on both sides.
const (
	CodeInternal      = -32000
	CodeAuth          = -32001
	CodeScope         = -32002
	CodeNotFound      = -32003
	CodeConflict      = -32004
	CodeRateLimited   = -32005
	CodeProvider      = -32006
	CodeInvalidConfig = -32007
	CodeParse         = -32600
	CodeBadMethod     = -32601
	CodeBadParams     = -32602
)

type KindMapping struct {
	Code      int
	DataKind  string
	Retryable bool
}

// MapKind maps an errx-style kind string to its wire mapping.
// Kept here (duplicated, no import) to preserve the zero-dependency rule.
func MapKind(kind string, retryableDefault bool) KindMapping {
	switch kind {
	case "auth":
		return KindMapping{Code: CodeAuth, DataKind: "auth", Retryable: false}
	case "scope":
		return KindMapping{Code: CodeScope, DataKind: "scope", Retryable: false}
	case "not_found":
		return KindMapping{Code: CodeNotFound, DataKind: "not_found", Retryable: false}
	case "conflict":
		return KindMapping{Code: CodeConflict, DataKind: "conflict", Retryable: false}
	case "rate_limited":
		return KindMapping{Code: CodeRateLimited, DataKind: "rate_limited", Retryable: true}
	case "provider":
		return KindMapping{Code: CodeProvider, DataKind: "provider", Retryable: retryableDefault}
	case "context_overflow":
		return KindMapping{Code: CodeProvider, DataKind: "provider", Retryable: false}
	case "overloaded", "network":
		return KindMapping{Code: CodeProvider, DataKind: "provider", Retryable: true}
	case "content_filter":
		return KindMapping{Code: CodeProvider, DataKind: "provider", Retryable: false}
	case "invalid_config":
		return KindMapping{Code: CodeInvalidConfig, DataKind: "invalid_config", Retryable: false}
	case "cancelled":
		return KindMapping{Code: CodeInternal, DataKind: "internal", Retryable: false}
	default:
		return KindMapping{Code: CodeInternal, DataKind: "internal", Retryable: retryableDefault}
	}
}

func NewError(code int, message, kind string, retryable bool) *RPCError {
	return &RPCError{
		Code:    code,
		Message: message,
		Data: &ErrorData{
			Kind:      kind,
			Retryable: retryable,
		},
	}
}
