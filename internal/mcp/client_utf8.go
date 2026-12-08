//go:build !otto_mcp_provider_disabled

package mcp

import "otto/internal/rustutf8"

func lossyClientUTF8(raw []byte) string { return rustutf8.Lossy(raw) }
