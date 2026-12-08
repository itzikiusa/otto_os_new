package mcpstdio

import (
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"otto/internal/orderedjson"
)

type toolsCredentials struct {
	token                                          string
	base, sessionID, workspaceID, source, profiles *string
}

func toolsConfigPath(options Options) *string {
	for i, arg := range options.Args {
		if arg == "--config" {
			if i+1 < len(options.Args) {
				value := options.Args[i+1]
				return &value
			}
			return nil
		}
		if strings.HasPrefix(arg, "--config=") {
			value := strings.TrimPrefix(arg, "--config=")
			return &value
		}
	}
	value, ok := environment(options.LookupEnv, "OTTO_MCP_CONFIG")
	if !ok || value == "" {
		return nil
	}
	return &value
}
func loadCredentials(options Options) (toolsCredentials, error) {
	if token, ok := environment(options.LookupEnv, "OTTO_MCP_TOKEN"); ok && token != "" {
		optional := func(key string) *string {
			value, ok := environment(options.LookupEnv, key)
			if !ok || strings.TrimSpace(value) == "" {
				return nil
			}
			return &value
		}
		return toolsCredentials{token: token, base: optional("OTTO_MCP_BASE"), sessionID: optional("OTTO_SESSION_ID"), workspaceID: optional("OTTO_WORKSPACE_ID"), source: optional("OTTO_SESSION_SOURCE"), profiles: optional("OTTO_MCP_PROFILES")}, nil
	}
	path := toolsConfigPath(options)
	if path == nil {
		return toolsCredentials{}, errors.New("no OTTO_MCP_TOKEN and no --config/OTTO_MCP_CONFIG creds file (the first-party tools require a per-session token)")
	}
	raw, err := options.ReadFile(*path)
	if err != nil {
		return toolsCredentials{}, fmt.Errorf("read creds %s: %w", *path, err)
	}
	if !utf8.Valid(raw) {
		return toolsCredentials{}, fmt.Errorf("read creds %s: stream did not contain valid UTF-8", *path)
	}
	value, err := orderedjson.Decode(raw)
	if err != nil {
		return toolsCredentials{}, fmt.Errorf("parse creds: %w", err)
	}
	token := serverString(value, "token")
	if token == "" {
		return toolsCredentials{}, errors.New("creds file has no `token`")
	}
	optional := func(key string) *string {
		v, ok := serverValue(value, key).(string)
		if !ok || v == "" {
			return nil
		}
		return &v
	}
	return toolsCredentials{token: token, base: optional("base"), sessionID: optional("session_id"), workspaceID: optional("workspace_id"), source: optional("source"), profiles: optional("profiles")}, nil
}
