package sessiontranscripthttp

import (
	"net/http"
	"strings"
)

type route struct {
	pattern, allow, id, extra, action string
	allowed                           bool
}

func lookup(r *http.Request) route {
	p := r.URL.EscapedPath()
	read := r.Method == "GET" || r.Method == "HEAD"
	if tail, ok := strings.CutPrefix(p, "/api/v1/workspaces/"); ok {
		parts := strings.Split(tail, "/")
		if len(parts) == 3 && parts[0] != "" && parts[1] == "transcript" && parts[2] == "touch" {
			return route{"/api/v1/workspaces/{wid}/transcript/touch", "POST", parts[0], "", "workspace-touch", r.Method == "POST"}
		}
		if len(parts) == 2 && parts[0] != "" && parts[1] == "history" {
			return route{"/api/v1/workspaces/{wid}/history", "GET,HEAD", parts[0], "", "history-list", read}
		}
		rt := route{allow: "GET,HEAD", id: parts[0], allowed: read}
		if parts[0] != "" && len(parts) >= 3 && parts[1] == "history" {
			switch {
			case len(parts) == 3 && (parts[2] == "import" || parts[2] == "rescan"):
				rt.pattern = "/api/v1/workspaces/{wid}/history/" + parts[2]
				rt.action = "history-" + parts[2]
				rt.allow = "POST"
				rt.allowed = r.Method == "POST"
			case len(parts) == 3 && parts[2] == "page":
				rt.pattern = "/api/v1/workspaces/{wid}/history/page"
				rt.action = "history-page"
			case len(parts) == 3 && parts[2] == "transcript":
				rt.pattern = "/api/v1/workspaces/{wid}/history/transcript"
				rt.action = "history-transcript"
			case len(parts) == 3 && parts[2] == "artifacts":
				rt.pattern = "/api/v1/workspaces/{wid}/history/artifacts"
				rt.action = "history-artifacts"
			case len(parts) == 5 && parts[2] == "transcript" && parts[3] == "images" && parts[4] != "":
				rt.pattern = "/api/v1/workspaces/{wid}/history/transcript/images/{img_id}"
				rt.action = "history-image"
				rt.extra = parts[4]
			}
			return rt
		}
		return route{}
	}
	tail, ok := strings.CutPrefix(p, "/api/v1/sessions/")
	if !ok {
		return route{}
	}
	parts := strings.Split(tail, "/")
	if len(parts) < 2 || parts[0] == "" {
		return route{}
	}
	rt := route{allow: "GET,HEAD", id: parts[0], allowed: read}
	switch {
	case len(parts) == 2 && parts[1] == "tasks":
		rt.pattern = "/api/v1/sessions/{id}/tasks"
		rt.action = "task"
		rt.allow = "POST"
		rt.allowed = r.Method == "POST"
	case len(parts) == 2 && parts[1] == "inbox":
		rt.pattern = "/api/v1/sessions/{id}/inbox"
		rt.action = "inbox"
		rt.allow = "POST"
		rt.allowed = r.Method == "POST"
	case len(parts) == 2 && parts[1] == "transcript":
		rt.pattern = "/api/v1/sessions/{id}/transcript"
	case len(parts) == 2 && parts[1] == "artifacts":
		rt.pattern = "/api/v1/sessions/{id}/artifacts"
		rt.action = "artifacts"
	case len(parts) == 3 && parts[1] == "artifacts" && parts[2] != "":
		rt.pattern = "/api/v1/sessions/{id}/artifacts/{artifact_id}"
		rt.action = "artifact"
		rt.extra = parts[2]
	case len(parts) == 3 && parts[1] == "transcript" && parts[2] == "touch":
		rt.pattern = "/api/v1/sessions/{id}/transcript/touch"
		rt.action = "touch"
		rt.allow = "POST"
		rt.allowed = r.Method == "POST"
	case len(parts) == 4 && parts[1] == "transcript" && parts[3] != "":
		rt.extra = parts[3]
		switch parts[2] {
		case "images":
			rt.pattern = "/api/v1/sessions/{id}/transcript/images/{img_id}"
			rt.action = "image"
		case "tool":
			rt.pattern = "/api/v1/sessions/{id}/transcript/tool/{tool_id}"
			rt.action = "tool"
		}
	}
	return rt
}
