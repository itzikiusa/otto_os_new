package k8s

import "context"

// MonitorSink is the source K8sCtx boundary. The daemon owns the real usage
// engine and its lifetime; a nil or unavailable sink never implies successful
// monitor enablement or synthetic query rows.
type MonitorSink interface {
	Available() bool
	Exec(context.Context, string) error
	InsertNDJSON(context.Context, string, string) error
	QueryRows(context.Context, string) ([]any, error)
}
