package designhallhttp

import (
	"fmt"
	"net/http"
	"otto/internal/auth"
	"otto/internal/chronotime"
	"otto/internal/designhall"
	"otto/internal/httpjson"
	"otto/internal/rustdebug"
	"otto/internal/rustutf8"
	"strconv"
	"strings"
)

type query map[string]string

// Form decoding follows serde_urlencoded: semicolons are ordinary bytes,
// malformed percent escapes survive, invalid UTF-8 becomes replacement text.
func formPart(s string) string {
	b := []byte{}
	for i := 0; i < len(s); i++ {
		if s[i] == '+' {
			b = append(b, ' ')
		} else if s[i] == '%' && i+2 < len(s) {
			n, e := strconv.ParseUint(s[i+1:i+3], 16, 8)
			if e == nil {
				b = append(b, byte(n))
				i += 2
			} else {
				b = append(b, s[i])
			}
		} else {
			b = append(b, s[i])
		}
	}
	return rustutf8.Lossy(b)
}
func getQuery(w http.ResponseWriter, r *http.Request, keys string) (query, bool) {
	known := map[string]bool{}
	for _, k := range strings.Fields(keys) {
		known[k] = true
	}
	q := query{}
	for _, pair := range strings.Split(r.URL.RawQuery, "&") {
		if pair == "" {
			continue
		}
		k, v, _ := strings.Cut(pair, "=")
		k = formPart(k)
		if !known[k] {
			continue
		}
		if _, ok := q[k]; ok {
			httpjson.Text(w, 400, "Failed to deserialize query string: duplicate field `"+k+"`")
			return nil, false
		}
		q[k] = formPart(v)
		switch k {
		case "include_archived", "include_children", "content", "hard":
			if q[k] != "true" && q[k] != "false" {
				httpjson.Text(w, 400, "Failed to deserialize query string: "+k+": provided string was not `true` or `false`")
				return nil, false
			}
		case "limit", "offset":
			if _, e := strconv.ParseInt(q[k], 10, 64); e != nil {
				msg := "invalid digit found in string"
				if q[k] == "" {
					msg = "cannot parse integer from empty string"
				} else if ne, ok := e.(*strconv.NumError); ok && ne.Err == strconv.ErrRange {
					msg = "number too large to fit in target type"
					if strings.HasPrefix(q[k], "-") {
						msg = "number too small to fit in target type"
					}
				}
				httpjson.Text(w, 400, "Failed to deserialize query string: "+k+": "+msg)
				return nil, false
			}
		}
	}
	return q, true
}
func (q query) ptr(k string) *string {
	v, ok := q[k]
	if !ok {
		return nil
	}
	return &v
}
func (q query) num(k string, def int64) int64 {
	v, ok := q[k]
	if !ok {
		return def
	}
	n, _ := strconv.ParseInt(v, 10, 64)
	return n
}
func (q query) yes(k string) bool { return q[k] == "true" }
func normTime(s *string) (*string, error) {
	if s == nil || strings.TrimSpace(*s) == "" {
		return nil, nil
	}
	v := strings.TrimSpace(*s)
	t, e := chronotime.ParseRFC3339(v)
	if e != nil {
		return nil, invalid("bad timestamp " + rustdebug.Quote(v) + ": " + e.Error())
	}
	out := designhall.Stamp(t)
	return &out, nil
}

const artifactKeys = "q workspace_id project_id studio format status story_id include_children author_kind since until include_archived limit offset cursor"

func (h *Handler) filter(r *http.Request, a auth.Context, q query, limit int64) (designhall.ArtifactFilter, error) {
	f := designhall.ArtifactFilter{ProjectID: q.ptr("project_id"), Studio: q.ptr("studio"), Format: q.ptr("format"), Status: q.ptr("status"), StoryID: q.ptr("story_id"), IncludeChildren: q.yes("include_children"), AuthorKind: q.ptr("author_kind"), IncludeArchived: q.yes("include_archived"), Limit: q.num("limit", limit), Offset: q.num("offset", 0)}
	var e error
	f.Workspaces, e = h.visible(r, a.EffectiveUser, q.ptr("workspace_id"))
	if e != nil {
		return f, e
	}
	if f.Status != nil {
		switch *f.Status {
		case "draft", "review", "approved", "shipped", "archived":
		default:
			return f, invalid(fmt.Sprintf("unknown status %s", rustdebug.Quote(*f.Status)))
		}
	}
	f.Since, e = normTime(q.ptr("since"))
	if e != nil {
		return f, e
	}
	f.Until, e = normTime(q.ptr("until"))
	if e != nil {
		return f, e
	}
	if c := q.ptr("cursor"); c != nil && strings.TrimSpace(*c) != "" {
		p, err := designhall.ParseCursor(strings.TrimSpace(*c))
		if err != nil {
			return f, err
		}
		f.Cursor = &p
	}
	return f, nil
}
