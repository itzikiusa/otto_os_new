package filesystemhttp

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"otto/internal/auth"
	"otto/internal/identity"
)

const (
	maxNotebookSpecBytes = 64 << 10
	maxNotebookSpecDirs  = 16
	maxNotebookSpecs     = 128
)

type ideNotebookKernelsReq struct {
	Target struct {
		Kind         string `json:"kind"`
		Root         string `json:"root"`
		ConnectionID string `json:"connection_id"`
	} `json:"target"`
	NotebookPath *string `json:"notebook_path"`
}

type ideNotebookKernel struct {
	ID          string `json:"id"`
	DisplayName string `json:"display_name"`
	Language    string `json:"language"`
	Interpreter string `json:"interpreter"`
	Kind        string `json:"kind"`
	SpecName    string `json:"spec_name"`
	Origin      string `json:"origin"`
	Active      bool   `json:"active"`
	NeedsTrust  bool   `json:"needs_trust"`
	Debugger    bool   `json:"debugger"`
}

func (h *handler) serveIDENotebookKernels(w http.ResponseWriter, r *http.Request, actor auth.Context) {
	var req ideNotebookKernelsReq
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	if decoder.Decode(&req) != nil || decoder.Decode(new(any)) != io.EOF {
		problem(w, r, invalid("invalid notebook kernels request"))
		return
	}
	if (req.Target.Kind != "" && req.Target.Kind != "local") || req.Target.ConnectionID != "" {
		problem(w, r, invalid("notebook kernels currently support local workspaces only"))
		return
	}
	user := actor.EffectiveUser
	user.IsRoot = auth.RootAuthority(r.Context(), user)
	value, err := filesystemWork(r.Context(), readPool, 10*time.Second, func(ctx context.Context) (any, error) {
		kernels, err := h.registeredNotebookKernels(ctx, user, req.Target.Root)
		if err != nil {
			return nil, err
		}
		// Discovery is project-wide. notebook_path belongs to the existing wire
		// shape, but there is no live session to look up in this metadata slice.
		return map[string]any{
			"kernels": kernels, "accelerators": []any{}, "execution_count": 0,
			"active_session_id": nil, "active_interpreter": nil, "kernel_status": nil,
		}, nil
	})
	if err != nil {
		problem(w, r, err)
		return
	}
	respond(w, r, http.StatusOK, value)
}

func (h *handler) registeredNotebookKernels(ctx context.Context, user identity.User, rawRoot string) ([]ideNotebookKernel, error) {
	project, err := h.openIDEProject(ctx, user, rawRoot, false)
	if err != nil {
		return nil, err
	}
	defer project.dir.Close()
	settings, err := h.readIDESavedSettings(ctx, user, project.path)
	if err != nil {
		return nil, err
	}
	kernels := []ideNotebookKernel{}
	for _, saved := range settings.Env.EnvVars {
		if saved.Key == "JUPYTER_PATH" && !saved.Secret && saved.Value != nil {
			return h.scanNotebookSpecs(ctx, user, project.path, *saved.Value)
		}
	}
	return kernels, nil
}

func (h *handler) scanNotebookSpecs(ctx context.Context, user identity.User, projectRoot, paths string) ([]ideNotebookKernel, error) {
	kernels := []ideNotebookKernel{}
	seen := map[string]bool{}
	directories := strings.SplitN(paths, string(filepath.ListSeparator), maxNotebookSpecDirs+1)
	for _, raw := range directories[:min(len(directories), maxNotebookSpecDirs)] {
		if err := checkCancel(ctx); err != nil {
			return nil, err
		}
		raw = strings.TrimSpace(raw)
		if !filepath.IsAbs(raw) {
			continue
		}
		dir, err := canonicalIDE(filepath.Join(raw, "kernels"))
		if err != nil || !within(dir, projectRoot) || seen[dir] {
			continue
		}
		seen[dir] = true
		authorized, err := h.openIDEProject(ctx, user, dir, false)
		if err != nil || !within(authorized.path, projectRoot) {
			if err == nil {
				authorized.dir.Close()
			}
			continue
		}
		file, err := authorized.dir.Open(".")
		authorized.dir.Close()
		if err != nil {
			continue
		}
		entries, err := file.ReadDir(maxNotebookSpecs + 1)
		file.Close()
		if (err != nil && err != io.EOF) || len(entries) > maxNotebookSpecs {
			continue
		}
		sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
		for _, entry := range entries {
			if err := checkCancel(ctx); err != nil {
				return nil, err
			}
			if entry.IsDir() {
				spec, ok := h.readNotebookSpec(ctx, user, projectRoot, filepath.Join(authorized.path, entry.Name(), "kernel.json"), entry.Name())
				if ok {
					spec.Active = len(kernels) == 0
					kernels = append(kernels, spec)
				}
			}
			if len(kernels) == maxNotebookSpecs {
				return kernels, nil
			}
		}
	}
	return kernels, nil
}

func (h *handler) readNotebookSpec(ctx context.Context, user identity.User, root, path, name string) (ideNotebookKernel, bool) {
	target, err := h.resolveIDEFile(ctx, user, root, path, false)
	if err != nil {
		return ideNotebookKernel{}, false
	}
	defer target.dir.Close()
	// A spec is owned by the directory containing its actual kernel.json.
	if target.path != path {
		return ideNotebookKernel{}, false
	}
	file, _, err := target.open()
	if err != nil {
		return ideNotebookKernel{}, false
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, maxNotebookSpecBytes+1))
	if err != nil || len(raw) > maxNotebookSpecBytes {
		return ideNotebookKernel{}, false
	}
	var spec struct {
		Argv        []string `json:"argv"`
		DisplayName string   `json:"display_name"`
		Language    string   `json:"language"`
		Metadata    struct {
			Debugger bool `json:"debugger"`
		} `json:"metadata"`
	}
	if json.Unmarshal(raw, &spec) != nil || len(spec.Argv) == 0 || spec.Argv[0] == "" ||
		spec.DisplayName == "" || spec.Language == "" {
		return ideNotebookKernel{}, false
	}
	return ideNotebookKernel{
		ID: "jupyter:" + filepath.Dir(target.path), DisplayName: spec.DisplayName,
		Language: spec.Language, Interpreter: spec.Argv[0], Kind: "jupyter",
		SpecName: name, Origin: "workspace", NeedsTrust: true, Debugger: spec.Metadata.Debugger,
	}, true
}
