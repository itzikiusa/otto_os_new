package mcp

import (
	"context"
	"time"

	"otto/internal/core"
	"otto/internal/orderedjson"
)

const OperationTimeout = 20 * time.Second
const GatewayCallTimeout = 3*OperationTimeout + 5*time.Second

type CallResult struct {
	Content any
	IsError bool
	Bytes   int
}

type CheckedCallError struct {
	Denied bool
	Cause  error
}

func (e *CheckedCallError) Error() string { return e.Cause.Error() }
func (e *CheckedCallError) Unwrap() error { return e.Cause }

// providerTransport is the saved-server delivery boundary. The service keeps
// registry, scope, governance, audit, and metadata projection on the host.
type providerTransport interface {
	Checkout(ServerDetail) (providerLease, error)
	borrowRecent(string) providerLease
	UsedAgo(string) *time.Duration
	ReapIdle()
	Evict(string)
	Len() int
	Close()
}

type providerLease interface {
	Client() providerClient
	Release()
}

type providerClient interface {
	ListTools(context.Context) ([]any, error)
	Health(context.Context) error
	HasLiveSession() bool
	CallToolChecked(context.Context, string, any, func(context.Context) error) (CallResult, error)
}

func providerDisabledError() error {
	return core.Error{Kind: core.Upstream, Detail: "installed MCP runtime is disabled in this edition"}
}

type disabledProviderTransport struct{}

func (disabledProviderTransport) Checkout(ServerDetail) (providerLease, error) {
	return nil, providerDisabledError()
}
func (disabledProviderTransport) borrowRecent(string) providerLease { return nil }
func (disabledProviderTransport) UsedAgo(string) *time.Duration    { return nil }
func (disabledProviderTransport) ReapIdle()                        {}
func (disabledProviderTransport) Evict(string)                     {}
func (disabledProviderTransport) Len() int                         { return 0 }
func (disabledProviderTransport) Close()                           {}

func clientObject(value any) map[string]any {
	if ordered, ok := value.(*orderedjson.Object); ok {
		if ordered == nil {
			return nil
		}
		object := make(map[string]any, ordered.Len())
		ordered.Range(func(k string, v any) bool { object[k] = v; return true })
		return object
	}
	object, _ := value.(map[string]any)
	return object
}
