//go:build darwin || linux

package proofhttp

import (
	"context"
	"encoding/json"
	"net/http"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/httpjson"
	"otto/internal/mcp/caller"
	"otto/internal/proof"
	"otto/internal/sessionsrepo"
	"path/filepath"
	"strings"
)

func (h *Handler) requireAssembleCWD(ctx context.Context, a auth.Context, pack proof.Pack, cwd string) error {
	if a.EffectiveUser.IsRoot && caller.IsHuman(a) {
		return nil
	}
	refused := func() error {
		return core.Error{Kind: core.Forbidden, Detail: "cwd must be inside this pack's workspace, one of its repos or its session"}
	}
	want, err := filepath.EvalSymlinks(cwd)
	if err != nil {
		return refused()
	}
	want, err = filepath.Abs(want)
	if err != nil {
		return refused()
	}
	roots := []string{}
	var workspaceRoot string
	if err = h.o.Store.Reader.QueryRowContext(ctx, `SELECT root_path FROM workspaces WHERE id=?`, pack.WorkspaceID).Scan(&workspaceRoot); err == nil {
		roots = append(roots, workspaceRoot)
	}
	if repos, err := h.git.ListWorkspaceRepos(ctx, pack.WorkspaceID); err == nil {
		for _, repo := range repos {
			roots = append(roots, repo.Path)
		}
	}
	sessions := []string{}
	if sid := caller.CallingSession(a); sid != nil {
		sessions = append(sessions, *sid)
	}
	if pack.WorkItemKind == proof.WorkItemSession {
		sessions = append(sessions, pack.WorkItemID)
	}
	for _, sid := range sessions {
		if session, err := sessionsrepo.New(h.o.Store).Get(ctx, sid); err == nil && session.WorkspaceID == pack.WorkspaceID {
			roots = append(roots, session.CWD)
		}
	}
	for _, root := range roots {
		if strings.TrimSpace(root) == "" {
			continue
		}
		canonical, err := filepath.EvalSymlinks(root)
		if err != nil {
			continue
		}
		canonical, err = filepath.Abs(canonical)
		if err != nil {
			continue
		}
		relative, err := filepath.Rel(canonical, want)
		if err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
			return nil
		}
	}
	return refused()
}

type AssembleCommand struct {
	Cmd  string  `json:"cmd"`
	Kind *string `json:"kind"`
}
type AssembledCommand struct {
	Cmd    string                `json:"cmd"`
	Status *proof.ArtifactStatus `json:"status"`
	Error  *string               `json:"error"`
}
type AssembleSummary struct {
	Diff     *proof.DiffAssembly `json:"diff"`
	Commands []AssembledCommand  `json:"commands"`
}
type AssembleResponse struct {
	PackResponse
	Assembled AssembleSummary `json:"assembled"`
}

func (h *Handler) assemble(w http.ResponseWriter, r *http.Request, a auth.Context, params map[string]string) {
	commandSchema := httpjson.Schema{Name: "AssembleCmd", Fields: []httpjson.Field{{Name: "cmd", Kind: httpjson.String, Required: true}, {Name: "kind", Kind: httpjson.String, Nullable: true}}}
	fields, ok := httpjson.Decode(w, r, httpjson.Schema{Name: "AssembleReq", Fields: []httpjson.Field{{Name: "cwd", Kind: httpjson.String, Nullable: true}, {Name: "base", Kind: httpjson.String, Nullable: true}, {Name: "commands", Kind: httpjson.Array, Nullable: true, Element: &httpjson.Field{Kind: httpjson.Struct, Schema: &commandSchema}}}})
	if !ok {
		return
	}
	commands := []AssembleCommand{}
	if raw := fields["commands"]; len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &commands); err != nil {
			problem(w, r, err)
			return
		}
	}
	if err := requirePersonForCommands(a, len(commands)); err != nil {
		problem(w, r, err)
		return
	}
	pack, err := h.packFor(r.Context(), a, params["id"], auth.Editor)
	if err != nil {
		problem(w, r, err)
		return
	}
	summary := AssembleSummary{Commands: []AssembledCommand{}}
	if cwd := httpjson.StringField(fields, "cwd"); cwd != nil {
		if err = h.requireAssembleCWD(r.Context(), a, pack, *cwd); err != nil {
			problem(w, r, err)
			return
		}
		git, closeGit, err := h.git.OpenRepoReader(r.Context(), *cwd, caller.IsHuman(a))
		if err != nil {
			problem(w, r, err)
			return
		}
		if closeGit != nil {
			defer closeGit()
		}
		diff, err := h.o.Service.AssembleDiffFrom(r.Context(), pack, git, httpjson.StringField(fields, "base"))
		if err != nil {
			problem(w, r, err)
			return
		}
		summary.Diff = &diff
		for _, command := range commands {
			ran, err := h.o.Service.RunCommandArtifactFrom(r.Context(), pack, git, command.Cmd, command.Kind)
			row := AssembledCommand{Cmd: command.Cmd}
			if err != nil {
				message := err.Error()
				row.Error = &message
			} else {
				row.Status = &ran
			}
			summary.Commands = append(summary.Commands, row)
		}
	}
	pack, err = h.o.Service.RecomputeAndEmit(r.Context(), pack.ID)
	if err != nil {
		problem(w, r, err)
		return
	}
	response, err := h.packResponse(r.Context(), pack)
	if err != nil {
		problem(w, r, err)
		return
	}
	writeJSON(w, r, 200, AssembleResponse{response, summary})
}
