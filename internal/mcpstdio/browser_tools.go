package mcpstdio

import (
	"context"
	"fmt"
	"net/http"
	"otto/internal/mcp/outward"
	"otto/internal/orderedjson"
	"strings"
	"time"
)

const toolsSummarizeTimeout = 15 * time.Minute

// Browser authority, SSRF policy and credential access remain in the daemon's
// concrete browser routes. This process never receives the login password.
func toolsRunBrowser(ctx context.Context, h *toolsHTTP, name string, args any) (any, *int64, error) {
	e := func(key string, value any) orderedjson.Entry { return orderedjson.Entry{Key: key, Value: value} }
	finish := func(value any, err error) (any, *int64, error) {
		if err != nil {
			return nil, nil, err
		}
		out, rows := toolsFinalize(value)
		return out, rows, nil
	}
	if name != "browser_navigate" && name != "browser_page" && name != "browser_query" && name != "browser_summarize" && name != "browser_marks" && name != "browser_login" {
		return nil, nil, fmt.Errorf("unknown tool `%s`", name)
	}
	if h.creds.workspaceID == nil {
		suffix := map[string]string{"browser_page": "; cannot fetch a page", "browser_query": "; cannot query a page", "browser_summarize": "; cannot summarize a page", "browser_marks": "; cannot list marks", "browser_login": "; cannot sign in"}[name]
		return nil, nil, fmt.Errorf("no workspace context (OTTO_WORKSPACE_ID unset)%s", suffix)
	}
	base := "/workspaces/" + outward.Segment(*h.creds.workspaceID) + "/browser/"
	switch name {
	case "browser_navigate":
		url, err := toolsArgString(args, "url")
		if err != nil {
			return nil, nil, err
		}
		body := serverObject(e("url", url))
		tab, err := h.json(ctx, http.MethodPost, base+"tabs", body, toolsCallTimeout)
		if err != nil {
			return nil, nil, err
		}
		id, ok := serverValue(tab, "id").(string)
		if !ok {
			return nil, nil, fmt.Errorf("daemon did not return a tab id")
		}
		path := "/browser/tabs/" + outward.Segment(id)
		updated, err := h.json(ctx, http.MethodPatch, path, body, toolsCallTimeout)
		if err != nil {
			_ = h.delete(ctx, path)
			return nil, nil, err
		}
		title, present := serverField(updated, "title")
		if !present {
			title = ""
		}
		return finish(serverObject(e("ok", true), e("title", orderedjson.Clone(title))), nil)
	case "browser_page", "browser_query", "browser_summarize":
		url, err := toolsArgString(args, "url")
		if err != nil {
			return nil, nil, err
		}
		var raw any
		switch name {
		case "browser_page":
			raw, err = h.json(ctx, http.MethodGet, base+"page?url="+outward.Segment(url)+"&include_html=0", nil, toolsCallTimeout)
			if err != nil {
				return nil, nil, err
			}
			out := orderedjson.New()
			for _, key := range []string{"markdown", "title", "engine", "degraded"} {
				out.Set(key, orderedjson.Clone(serverValue(raw, key)))
			}
			return finish(out, nil)
		case "browser_query":
			selector, argErr := toolsArgString(args, "selector")
			if argErr != nil {
				return nil, nil, argErr
			}
			raw, err = h.json(ctx, http.MethodGet, base+"query?url="+outward.Segment(url)+"&selector="+outward.Segment(selector), nil, toolsCallTimeout)
		case "browser_summarize":
			raw, err = h.json(ctx, http.MethodPost, base+"summarize", serverObject(e("url", url)), toolsSummarizeTimeout)
		}
		return finish(raw, err)
	case "browser_marks":
		path := base + "annotations"
		if url := strings.TrimSpace(serverString(args, "url")); url != "" {
			path += "?url=" + outward.Segment(url)
		}
		raw, err := h.json(ctx, http.MethodGet, path, nil, toolsCallTimeout)
		if err != nil {
			return nil, nil, err
		}
		records, _ := raw.([]any)
		marks := []any{}
		for _, record := range records {
			excerpt := []rune(serverString(record, "excerpt"))
			if len(excerpt) > 1000 {
				excerpt = excerpt[:1000]
			}
			marks = append(marks, serverObject(e("id", orderedjson.Clone(serverValue(record, "id"))), e("url", orderedjson.Clone(serverValue(record, "url"))), e("selector", orderedjson.Clone(serverValue(record, "selector"))), e("text", orderedjson.Clone(serverValue(record, "text"))), e("excerpt", string(excerpt)), e("comment", orderedjson.Clone(serverValue(record, "comment"))), e("created_at", orderedjson.Clone(serverValue(record, "created_at")))))
		}
		return finish(serverObject(e("marks", marks)), nil)
	default:
		domain, err := toolsArgString(args, "domain")
		if err != nil {
			return nil, nil, err
		}
		raw, err := h.json(ctx, http.MethodPost, base+"login", serverObject(e("domain", domain)), toolsCallTimeout)
		return finish(raw, err)
	}
}
