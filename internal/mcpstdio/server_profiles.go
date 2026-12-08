package mcpstdio

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"otto/internal/mcp/profiles"
	"otto/internal/rustdebug"
)

func environment(lookup func(string) (string, bool), key string) (string, bool) {
	value, ok := lookup(key)
	return value, ok && utf8.ValidString(value)
}
func serverProfiles(args []string, lookup func(string) (string, bool)) (*string, error) {
	var raw string
	present := false
	for i, arg := range args {
		if arg == "--profile" {
			if i+1 < len(args) {
				raw, present = args[i+1], true
			}
			break
		}
		if strings.HasPrefix(arg, "--profile=") {
			raw, present = strings.TrimPrefix(arg, "--profile="), true
			break
		}
	}
	if !present {
		raw, present = environment(lookup, "OTTO_MCP_PROFILE")
	}
	if !present {
		return nil, nil
	}
	ids := profiles.ParseIDs(raw)
	for _, id := range ids {
		for _, r := range id {
			if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_') {
				return nil, fmt.Errorf("invalid MCP profile id %s in --profile / OTTO_MCP_PROFILE (ids are letters, digits, '-' and '_', comma-separated)", rustdebug.Quote(id))
			}
		}
	}
	if len(ids) == 0 {
		return nil, nil
	}
	joined := strings.Join(ids, ",")
	return &joined, nil
}
