package apiclientstream

import (
	"errors"
	"otto/internal/apiclient"
	"strings"
)

// serde_urlencoded's form decoder retains malformed percent escapes and uses
// lossy UTF-8. net/url.ParseQuery rejects accepted semicolons/escapes instead.
func parseWorkspaceQuery(raw string) (string, error) {
	seen := false
	wid := ""
	for _, entry := range strings.Split(raw, "&") {
		if entry == "" {
			continue
		}
		k, v, _ := strings.Cut(entry, "=")
		if apiclient.PercentDecode(k) != "workspace_id" {
			continue
		}
		if seen {
			return "", errors.New("duplicate field `workspace_id`")
		}
		seen = true
		wid = apiclient.PercentDecode(v)
	}
	if !seen {
		return "", errors.New("missing field `workspace_id`")
	}
	return wid, nil
}
