package githttp

import (
	"math"
	"net/http"
	"otto/internal/auth"
	"otto/internal/gitservice"
	"otto/internal/httpjson"
	"strings"
)

func (h *Handler) branchUpdateToUpstreamHTTP(w http.ResponseWriter, r *http.Request, a auth.Context, p map[string]string) {
	type updateReq struct {
		Branch string `json:"branch"`
		Ahead  int64  `json:"ahead"`
	}
	type updateResp struct {
		Status   gitservice.RepoStatus `json:"status"`
		Backup   string                `json:"backup"`
		AlsoKept *string               `json:"also_kept,omitempty"`
	}
	req, ok := decode[updateReq](w, r, httpjson.Schema{
		Name: "UpdateToUpstreamReq",
		Fields: []httpjson.Field{
			stringField("branch", true),
			field("ahead", httpjson.Int64, true, false),
		},
	})
	if !ok {
		return
	}
	if req.Ahead < 0 || req.Ahead > math.MaxUint32 {
		problem(w, r, invalid("ahead must be a non-negative 32-bit integer"))
		return
	}
	lock := h.repoLock(p["id"])
	lock.Lock()
	locked := true
	defer func() {
		if locked {
			lock.Unlock()
		}
	}()
	_, git, ok := h.repo(w, r, a, p["id"], auth.Editor)
	if !ok {
		return
	}
	moved, err := git.MoveToUpstream(r.Context(), strings.TrimSpace(req.Branch), uint32(req.Ahead))
	if err != nil {
		problem(w, r, err)
		return
	}
	lock.Unlock()
	locked = false
	status, err := git.Status(h.lifecycle)
	if err != nil {
		problem(w, r, err)
		return
	}
	writeJSON(w, r, 200, updateResp{
		Status:   status,
		Backup:   moved.Backup,
		AlsoKept: moved.AlsoKept,
	})
}
