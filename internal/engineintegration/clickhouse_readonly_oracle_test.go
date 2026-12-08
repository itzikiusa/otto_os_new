//go:build otto_clickhouse_interop

package engineintegration

import (
	"context"
	"errors"
	"regexp"

	"github.com/ClickHouse/ch-go/proto"
)

// Native CLI errors are text, unlike the typed preflight exception. Match the
// observed exception envelope and exact error code/token, never a port, host,
// partial number or generic transport message containing readonly.
var nativeCLIReadonlyException = regexp.MustCompile(`(?m)^(?:clickhouse native format error: (?:Error on processing query: )?)?Code: 164\.[ \t]+DB::Exception:[^\r\n]*\(READONLY\)(?:[ \t.,(]|$)`)

func nativeCLIReadonlyRejected(err error, completion string, outputBytes int) bool {
	if err == nil || completion != "" || outputBytes != 0 || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return false
	}
	return errors.Is(err, proto.ErrReadonly) || nativeCLIExactReadonlyPolicy(err) || nativeCLIReadonlyException.MatchString(err.Error())
}

// The managed-import policy is a local exact error, not a server diagnostic.
// Follow real wrappers without promoting generic text to policy authority.
func nativeCLIExactReadonlyPolicy(err error) bool {
	if err == nil {
		return false
	}
	if err.Error() == "clickhouse: raw import is forbidden by read-only execution" {
		return true
	}
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		for _, child := range joined.Unwrap() {
			if nativeCLIExactReadonlyPolicy(child) {
				return true
			}
		}
		return false
	}
	return nativeCLIExactReadonlyPolicy(errors.Unwrap(err))
}
