// Package browser ports the daemon reader engine. Native child views, remote
// Chromium and host authorization are separate owners and are not implied here.
package browser

import (
	"context"
	"fmt"
)

const (
	PageByteCap           = 2 * 1024 * 1024
	PageTimeoutSeconds    = 30
	PageCacheMaxEntries   = 32
	PageCacheMaxBytes     = 32 * 1024 * 1024
	QueryMaxMatches       = 500
	QueryOuterHTMLBytes   = 16 * 1024
	QueryTotalBytes       = 1024 * 1024
	QueryTruncationMarker = "…[truncated]"
)

type Page struct {
	URL      string `json:"url"`
	Title    string `json:"title"`
	HTML     string `json:"html"`
	Markdown string `json:"markdown"`
	Degraded bool   `json:"degraded"`
	Engine   string `json:"engine"`
}
type MatchedNode struct {
	Selector  string `json:"selector"`
	OuterHTML string `json:"outer_html"`
	Text      string `json:"text"`
}
type ErrorKind uint8

const (
	Unavailable ErrorKind = iota
	Navigation
	TooLarge
	Timeout
)

type EngineError struct {
	Kind    ErrorKind
	Message string
	Limit   int
	Seconds uint64
}

func (e *EngineError) Error() string {
	switch e.Kind {
	case Unavailable:
		return "engine unavailable: " + e.Message
	case Navigation:
		return "navigation failed: " + e.Message
	case TooLarge:
		return fmt.Sprintf("page too large (cap %d bytes)", e.Limit)
	case Timeout:
		return fmt.Sprintf("timed out after %ds", e.Seconds)
	default:
		return e.Message
	}
}
func UnsupportedLogin() *EngineError {
	return &EngineError{Kind: Unavailable, Message: "this engine does not support login()"}
}

// Engine values must honor cancellation. Callers authorize the initial URL;
// each engine remains responsible for guarding all outbound follow-up hops.
// Query is intentionally held until the source selector oracle is available.
type Engine interface {
	FetchPage(context.Context, string) (Page, error)
	Login(context.Context, string, string, string) (bool, error)
	Name() string
	Usable() bool
	OwnsProcess() bool
}

// Extractor must implement source HTML/selector semantics, not return a canned
// success. It is a required dependency until the oracle-backed port is ready.
type Extractor interface {
	Extract(context.Context, string, string, bool, string) (Page, error)
}
