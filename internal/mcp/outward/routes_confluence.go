package outward

import (
	"fmt"
	"otto/internal/core"
	"strings"
)

func confluenceRoute(tool string, args any) (SelfCall, error) {
	b := routeBuilder{args: args}
	account := b.required("account_id")
	switch tool {
	case "search_confluence":
		path := "/api/v1/issue/confluence/search?account_id=" + Segment(account)
		cql, _ := b.text("cql")
		query, _ := b.text("query")
		switch {
		case strings.TrimSpace(cql) != "":
			path += "&cql=" + Segment(cql)
		case strings.TrimSpace(query) != "":
			path += "&q=" + Segment(query)
		default:
			if b.err == nil {
				b.err = core.Error{Kind: core.Invalid, Detail: "search_confluence needs `query` or `cql`"}
			}
		}
		if objectValue(args, "full_text") == true {
			path += "&mode=text"
		}
		for _, key := range []string{"start", "limit"} {
			if value := U64Lenient(objectValue(args, key)); value != nil {
				path += fmt.Sprintf("&%s=%d", key, *value)
			}
		}
		if value, ok := b.text("space"); ok && value != "" {
			path += "&space=" + Segment(value)
		}
		return b.finish("GET", path, nil)
	case "get_confluence_page", "list_confluence_page_comments":
		page := b.required("page_id")
		path := "/api/v1/issue/confluence/pages/" + Segment(page)
		if tool == "list_confluence_page_comments" {
			path += "/comments"
		}
		return b.finish("GET", path+"?account_id="+Segment(account), nil)
	case "create_confluence_page":
		space, title := b.required("space_key"), b.required("title")
		body := map[string]any{"space_key": space, "title": title}
		b.strings(body, true, "body_md", "body_html", "parent_id")
		return b.finish("POST", "/api/v1/issue/confluence/pages?account_id="+Segment(account), body)
	case "update_confluence_page", "comment_confluence_page":
		page := b.required("page_id")
		body := map[string]any{}
		b.strings(body, true, "body_md", "body_html")
		method, path := "POST", "/api/v1/issue/confluence/pages/"+Segment(page)
		if tool == "update_confluence_page" {
			method = "PUT"
			b.strings(body, true, "title")
			if value := I64Lenient(objectValue(args, "base_version")); value != nil {
				body["base_version"] = *value
			}
		} else {
			path += "/comments"
		}
		return b.finish(method, path+"?account_id="+Segment(account), body)
	default:
		return SelfCall{}, unknownTool(tool)
	}
}
