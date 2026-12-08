// Package mcp implements the source MCP control-plane components. Risk labels
// are advisory inputs to governance; they never grant invocation authority.
package mcp

import "strings"

type Labels struct {
	RiskLabel, InjectionRisk string
	Mutating, SupportsDryRun bool
}

var dangerousKeywords = []string{"delete", "drop", "remove", "destroy", "exec", "execute", "deploy", "kill", "terminate", "purge", "wipe", "truncate", "shutdown", "revoke", "payment", "charge", "transfer", "send_money", "rm_"}
var writeKeywords = []string{"create", "update", "write", "set_", "put_", "post_", "send", "edit", "modify", "insert", "upload", "patch", "rename", "move", "add_", "publish", "merge"}
var injectionKeywords = []string{"fetch", "browse", "web", "url", "http", "search", "read_url", "scrape", "crawl", "download", "open_url", "request", "email", "inbox", "rss", "feed"}

func containsKeyword(text string, keywords []string) bool {
	for _, word := range keywords {
		if strings.Contains(text, word) {
			return true
		}
	}
	return false
}

func annotationBool(annotations any, key string) (bool, bool) {
	object := clientObject(annotations)
	value, ok := object[key].(bool)
	return value, ok
}

// LabelTool preserves source risk.rs annotation/keyword precedence, including
// conservative unknown labels and pure-local-only dry runs.
func LabelTool(name, description string, annotations any) Labels {
	hay := strings.ToLower(name) + " " + strings.ToLower(description)
	readOnly, readHint := annotationBool(annotations, "readOnlyHint")
	destructive, _ := annotationBool(annotations, "destructiveHint")
	labels := Labels{RiskLabel: "write", InjectionRisk: "medium", Mutating: true}
	switch {
	case destructive || containsKeyword(hay, dangerousKeywords):
		labels.RiskLabel = "dangerous"
	case readHint && readOnly:
		labels.RiskLabel = "read"
		labels.Mutating = false
	case containsKeyword(hay, writeKeywords) || (readHint && !readOnly):
		labels.RiskLabel = "write"
	}
	openWorld, _ := annotationBool(annotations, "openWorldHint")
	switch {
	case openWorld:
		labels.InjectionRisk = "high"
	case containsKeyword(hay, injectionKeywords):
		labels.InjectionRisk = "medium"
	case readHint && readOnly:
		labels.InjectionRisk = "low"
	}
	return labels
}
