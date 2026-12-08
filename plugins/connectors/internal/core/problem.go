package core

import "errors"

// Kind identifies a variant of the source otto_core::Error enum.
type Kind uint8

const (
	Internal Kind = iota
	NotFound
	Unauthorized
	Forbidden
	Conflict
	Invalid
	PayloadTooLarge
	UnsupportedMedia
	Upstream
)

// Error is the shared domain error. Detail is ignored for Unauthorized,
// whose source variant carries no payload.
type Error struct {
	Kind   Kind
	Detail string
}

func (e Error) Error() string {
	switch e.Kind {
	case NotFound:
		return "not found: " + e.Detail
	case Unauthorized:
		return "unauthorized"
	case Forbidden:
		return "forbidden: " + e.Detail
	case Conflict:
		return "conflict: " + e.Detail
	case Invalid:
		return "invalid: " + e.Detail
	case PayloadTooLarge:
		return "payload too large: " + e.Detail
	case UnsupportedMedia:
		return "unsupported media type: " + e.Detail
	case Upstream:
		return "upstream: " + e.Detail
	default:
		return "internal: " + e.Detail
	}
}

// Status preserves the HTTP mapping in otto-server/src/error.rs.
func (e Error) Status() int {
	switch e.Kind {
	case NotFound:
		return 404
	case Unauthorized:
		return 401
	case Forbidden:
		return 403
	case Conflict:
		return 409
	case Invalid:
		return 400
	case PayloadTooLarge:
		return 413
	case UnsupportedMedia:
		return 415
	case Upstream:
		return 502
	default:
		return 500
	}
}

// Code returns the stable machine-readable problem code.
func (e Error) Code() string {
	switch e.Kind {
	case NotFound:
		return "not_found"
	case Unauthorized:
		return "unauthorized"
	case Forbidden:
		return "forbidden"
	case Conflict:
		return "conflict"
	case Invalid:
		return "invalid"
	case PayloadTooLarge:
		return "payload_too_large"
	case UnsupportedMedia:
		return "unsupported_media_type"
	case Upstream:
		return "upstream"
	default:
		return "internal"
	}
}

// Problem is the source API's two-field JSON error response.
type Problem struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// AsProblem unwraps domain errors and preserves their source message. Other
// failures become Internal errors, retaining the same visible prefix contract.
func AsProblem(err error) (int, Problem) {
	var typed interface {
		error
		Status() int
		Code() string
	}
	var value Error
	var pointer *Error
	switch {
	case errors.As(err, &value):
		typed = value
	case errors.As(err, &pointer) && pointer != nil:
		typed = pointer
	default:
		detail := ""
		if err != nil {
			detail = err.Error()
		}
		typed = Error{Kind: Internal, Detail: detail}
	}
	return typed.Status(), Problem{Code: typed.Code(), Message: typed.Error()}
}
