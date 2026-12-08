package issueshttp

import (
	"encoding/json"
	"fmt"
	"net/http"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/httpjson"
	"otto/internal/issues"
	"strings"
)

func (h *Handler) registerConfluence() {
	for _, p := range []string{"spaces", "search"} {
		h.add("GET", "/issue/confluence/"+p, withOperation(p, h.confluenceRead))
	}
	h.add("POST", "/issue/confluence/pages", h.confluenceWrite)
	h.add("GET", "/issue/confluence/pages/{page_id}", withOperation("page", h.confluenceRead))
	h.add("PUT", "/issue/confluence/pages/{page_id}", h.confluenceWrite)
	h.add("GET", "/issue/confluence/pages/{page_id}/comments", withOperation("comments", h.confluenceRead))
	h.add("POST", "/issue/confluence/pages/{page_id}/comments", h.confluenceWrite)
}
func (h *Handler) confluenceClient(r *http.Request, p map[string]string, a auth.Context) (*issues.ConfluenceClient, error) {
	id, e := queryAccount(p)
	if e != nil {
		return nil, e
	}
	account, token, e := h.accountToken(r, id, a)
	if e != nil {
		return nil, e
	}
	if h.o.Clients != nil {
		return h.o.Clients.ConfluenceForAccount(account, token)
	}
	return issues.ConfluenceForAccount(account, token)
}
func pageResponse(p issues.ConfluencePage) issues.ConfluencePageResp {
	return issues.ConfluencePageResp{ID: p.ID, Title: p.Title, SpaceKey: p.SpaceKey, URL: p.URL, Version: p.Version, BodyMD: issues.StorageToMarkdown(p.BodyStorage)}
}
func (h *Handler) confluenceRead(w http.ResponseWriter, r *http.Request, a auth.Context, path map[string]string) {
	params := issueParams(r)
	if _, e := queryAccount(params); e != nil {
		problem(w, r, e)
		return
	}
	var cql string
	space := optionalParam(params, "space")
	if path["_operation"] == "search" {
		cql = strings.TrimSpace(params["cql"])
		if cql == "" {
			q, ok := params["q"]
			if !ok {
				problem(w, r, invalid("q (or cql) query param required"))
				return
			}
			if params["mode"] == "text" {
				cql = issues.BuildPageTextCQL(space, q)
			} else {
				cql = issues.BuildPageCQL(space, q)
			}
		}
	}
	client, e := h.confluenceClient(r, params, a)
	if e != nil {
		problem(w, r, e)
		return
	}
	var result any
	switch {
	case path["_operation"] == "spaces":
		items, truncated, err := client.ListSpacesPaged(r.Context())
		e = err
		result = listing(items, truncated, wantsMeta(params))
	case path["_operation"] == "search":
		result, e = client.SearchCQL(r.Context(), cql, space, queryU32(params["start"], 0), limitParam(params, 25))
	case path["_operation"] == "comments":
		result, e = client.ListComments(r.Context(), path["page_id"])
	default:
		var page issues.ConfluencePage
		page, e = client.GetPage(r.Context(), path["page_id"])
		if e == nil {
			result = pageResponse(page)
		}
	}
	if e != nil {
		problem(w, r, e)
		return
	}
	write(w, r, 200, result)
}
func (h *Handler) confluenceWrite(w http.ResponseWriter, r *http.Request, a auth.Context, path map[string]string) {
	params := issueParams(r)
	create := path["page_id"] == ""
	comment := r.Method == "POST" && path["page_id"] != ""
	fields, ok := httpjson.Decode(w, r, issues.ConfluenceRequestSchema(create, comment))
	if !ok {
		return
	}
	md, html := httpjson.StringField(fields, "body_md"), httpjson.StringField(fields, "body_html")
	if create {
		for _, field := range []string{"space_key", "title"} {
			if s := httpjson.StringField(fields, field); s == nil || strings.TrimSpace(*s) == "" {
				problem(w, r, invalid(field+" must not be empty"))
				return
			}
		}
	}
	var storage string
	var e error
	if comment {
		storage, e = resolveBody(md, html, "comment")
		if e != nil {
			problem(w, r, e)
			return
		}
	}
	client, e := h.confluenceClient(r, params, a)
	if e != nil {
		problem(w, r, e)
		return
	}
	if comment {
		ref, e := client.AddComment(r.Context(), path["page_id"], storage)
		if e != nil {
			problem(w, r, e)
			return
		}
		verification := client.VerifyComment(r.Context(), ref.ID, path["page_id"], storage)
		write(w, r, 200, issues.CommentWriteResp{CommentRef: ref, Verification: verification})
		return
	}
	if create {
		storage, e = resolveBody(md, html, "create page")
		if e != nil {
			problem(w, r, e)
			return
		}
		space, title := strings.TrimSpace(*httpjson.StringField(fields, "space_key")), strings.TrimSpace(*httpjson.StringField(fields, "title"))
		parent := httpjson.StringField(fields, "parent_id")
		if parent != nil {
			s := strings.TrimSpace(*parent)
			parent = nil
			if s != "" {
				parent = &s
			}
		}
		page, e := client.CreatePage(r.Context(), space, title, storage, parent)
		if e != nil {
			problem(w, r, e)
			return
		}
		verification := client.VerifyPage(r.Context(), page.ID, issues.PageExpect{Title: title, SpaceKey: &space, ParentID: parent, Version: 1, Storage: storage})
		write(w, r, 200, issues.PageWriteResp{ConfluencePageResp: pageResponse(page), Verification: verification})
		return
	}
	current, e := client.GetPage(r.Context(), path["page_id"])
	if e != nil {
		problem(w, r, e)
		return
	}
	if raw, ok := fields["base_version"]; ok && string(raw) != "null" {
		var base int64
		_ = json.Unmarshal(raw, &base)
		if base != current.Version {
			problem(w, r, core.Error{Kind: core.Conflict, Detail: fmt.Sprintf("page %s changed since version %d (now version %d) — re-read it and re-apply the edit", path["page_id"], base, current.Version)})
			return
		}
	}
	title := current.Title
	if v := httpjson.StringField(fields, "title"); v != nil && strings.TrimSpace(*v) != "" {
		title = strings.TrimSpace(*v)
	}
	storage, e = resolveBody(md, html, "update page")
	if e != nil {
		problem(w, r, e)
		return
	}
	page, e := client.UpdatePage(r.Context(), path["page_id"], title, storage, current.Version)
	if e != nil {
		problem(w, r, e)
		return
	}
	var space *string
	if current.SpaceKey != "" {
		space = &current.SpaceKey
	}
	verification := client.VerifyPage(r.Context(), path["page_id"], issues.PageExpect{Title: title, SpaceKey: space, Version: current.Version + 1, Storage: storage})
	write(w, r, 200, issues.PageWriteResp{ConfluencePageResp: pageResponse(page), Verification: verification})
}
