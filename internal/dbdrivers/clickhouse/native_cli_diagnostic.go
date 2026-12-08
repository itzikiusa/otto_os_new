package clickhouse

import (
	"bytes"
	"encoding/base64"
	"encoding/xml"
	"net/url"
	"otto/internal/dbdrivers/model"
	"sort"
	"strings"
)

// Native client diagnostics are untrusted text. Explicit registry credentials
// are per-query authority, not permission to persist them in a job error. Keep
// existing source DB-password redaction and preserve nonsecret error details.
func redactNativeCLIDiagnostic(raw []byte, cfg model.Config, assets NativeCLIAssets) string {
	text := string(raw)
	candidates := []string{}
	if cfg.Password != nil {
		candidates = append(candidates, *cfg.Password)
	}
	for _, asset := range assets.Bindings {
		if asset.Location != NativeCLIClientURL {
			continue
		}
		candidates = append(candidates, asset.Value)
		address, e := url.Parse(asset.Value)
		if e != nil {
			continue
		}
		if address.User != nil {
			candidates = append(candidates, address.User.String())
			if password, ok := address.User.Password(); ok && password != "" {
				candidates = append(candidates, password, base64.StdEncoding.EncodeToString([]byte(address.User.Username()+":"+password)))
			}
		}
		for _, values := range address.Query() {
			candidates = append(candidates, values...)
		}
	}
	unique := map[string]bool{}
	for _, value := range candidates {
		if value == "" {
			continue
		}
		var escaped bytes.Buffer
		_ = xml.EscapeText(&escaped, []byte(value))
		for _, variant := range []string{value, escaped.String(), url.QueryEscape(value), url.PathEscape(value)} {
			if variant != "" {
				unique[variant] = true
			}
		}
	}
	variants := make([]string, 0, len(unique))
	for value := range unique {
		variants = append(variants, value)
	}
	// Match only original input. Replacing sequentially would rescan inserted
	// markers when a short credential is also a substring of "[redacted]".
	// Longest-first preserves full/encoded values; equal lengths are deterministic.
	sort.Slice(variants, func(i, j int) bool {
		if len(variants[i]) != len(variants[j]) {
			return len(variants[i]) > len(variants[j])
		}
		return variants[i] < variants[j]
	})
	replacements := make([]string, 0, 2*len(variants))
	for _, value := range variants {
		replacements = append(replacements, value, "[redacted]")
	}
	return strings.NewReplacer(replacements...).Replace(text)
}
