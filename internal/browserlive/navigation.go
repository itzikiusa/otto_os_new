package browserlive

import (
	"context"
	whatwg "github.com/nlnwa/whatwg-url/url"
	"otto/internal/netguard"
	"strings"
)

func ValidateNavURL(ctx context.Context, raw string, guard *netguard.Guard) (string, error) {
	trimmed := strings.TrimSpace(raw)
	parsed, e := whatwg.Parse(trimmed)
	if e != nil {
		return "", &LiveError{Kind: LiveInvalid, Message: "not a valid URL"}
	}
	if parsed.Scheme() != "http" && parsed.Scheme() != "https" {
		return "", &LiveError{Kind: LiveInvalid, Message: "only http(s) URLs can be opened"}
	}
	if guard == nil {
		guard = &netguard.Guard{}
	}
	if e = guard.CheckURL(ctx, trimmed); e != nil {
		return "", &LiveError{Kind: LiveBlocked, Message: HostOf(trimmed), Cause: e}
	}
	return parsed.String(), nil
}
