package gitservice

import (
	"context"
	"encoding/json"
	"os/exec"
	"time"

	"otto/internal/core"
)

// InstalledLocalRefReq describes a purely local branch or tag ref mutation
// eligible for the verified installed Git RC6 worker (--mutations).
type InstalledLocalRefReq struct {
	Operation  string
	Name       string
	From       string
	StartPoint string
	SHA        string
	Message    string
}

// InstalledLocalRefs runs only after host authorization and ref validation.
// A true return value consumes the write, including when the acknowledgment is lost.
type InstalledLocalRefs func(context.Context, *LocalGit, InstalledLocalRefReq) (bool, error)

func isFullHexSHA40(s string) bool {
	if len(s) != 40 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

// AllowsInstalledLocalRefs rejects partial-clone settings and keeps every
// tag creation on stock Git when effective signing configuration is present.
func (g *LocalGit) AllowsInstalledLocalRefs(ctx context.Context, creatingTag bool) bool {
	pattern := `^(extensions\.partialclone|remote\..*\.promisor)$`
	if creatingTag {
		pattern = `^(extensions\.partialclone|remote\..*\.promisor|tag\.gpgsign|tag\.forcesignannotated|commit\.gpgsign)$`
	}
	out, err := g.raw(ctx, []string{"config", "--get-regexp", pattern}, nil, nil, localRead)
	return err == nil && out.code == 1
}

type installedRefReply struct {
	Outcome string  `json:"outcome"`
	Code    *int    `json:"code"`
	Stderr  *string `json:"stderr"`
	Stdout  *string `json:"stdout"`
}

// RunInstalledLocalRef leaves the caller's repo lock held until the process is
// reaped. Once Start succeeds, even a broken transport consumes the mutation.
func (g *LocalGit) RunInstalledLocalRef(program string, recheck func() bool, req InstalledLocalRefReq) (bool, error) {
	var input any
	switch req.Operation {
	case "create_branch":
		var payload struct {
			Operation  string `json:"operation"`
			Path       string `json:"path"`
			Name       string `json:"name"`
			StartPoint string `json:"start_point,omitempty"`
		}
		payload.Operation = "create_branch"
		payload.Path = g.path
		payload.Name = req.Name
		payload.StartPoint = req.StartPoint
		input = payload
	case "rename_branch":
		input = struct {
			Operation string `json:"operation"`
			Path      string `json:"path"`
			From      string `json:"from"`
			Name      string `json:"name"`
		}{"rename_branch", g.path, req.From, req.Name}
	case "create_tag":
		if !isFullHexSHA40(req.SHA) {
			return false, nil
		}
		input = struct {
			Operation string `json:"operation"`
			Path      string `json:"path"`
			Name      string `json:"name"`
			SHA       string `json:"sha"`
		}{"create_tag", g.path, req.Name, req.SHA}
	case "create_annotated_tag":
		if !isFullHexSHA40(req.SHA) || req.Message == "" {
			return false, nil
		}
		input = struct {
			Operation string `json:"operation"`
			Path      string `json:"path"`
			Name      string `json:"name"`
			SHA       string `json:"sha"`
			Message   string `json:"message"`
		}{"create_annotated_tag", g.path, req.Name, req.SHA, req.Message}
	case "delete_tag":
		input = struct {
			Operation string `json:"operation"`
			Path      string `json:"path"`
			Name      string `json:"name"`
		}{"delete_tag", g.path, req.Name}
	default:
		return false, nil
	}
	frame, err := json.Marshal(struct {
		Version int `json:"version"`
		Input   any `json:"input"`
	}{1, input})
	if err != nil || len(frame) > 64<<10 {
		return false, nil
	}
	ctx, cancel := context.WithTimeout(g.lifecycle, g.options.LocalTimeout)
	defer cancel()
	reply, dispatched := runLocalRefAttempt(ctx, program, recheck, frame)
	if !dispatched {
		return false, nil
	}
	switch reply.Outcome {
	case "applied":
		return true, nil
	case "exited":
		return true, classifyError(*reply.Stderr, *reply.Stdout, *reply.Code)
	default:
		return true, core.Error{Kind: core.Upstream, Detail: "Git may have completed the operation. Refresh repository status before retrying."}
	}
}

func runLocalRefAttempt(ctx context.Context, program string, recheck func() bool, frame []byte) (installedRefReply, bool) {
	cmd := exec.Command(program, "--mutations")
	output := configureInstalledGitCommand(cmd, frame)
	if output == nil || ctx.Err() != nil || !recheck() {
		return installedRefReply{}, false
	}
	cmd.WaitDelay = 2 * time.Second
	control := newGitStopControl(ctx)
	defer control.cancel()
	dispatched := false
	err := runGitOwned(cmd, control, func() bool { return control.force.Load() }, func() {}, func() {
		dispatched = true
	})
	if err != nil || ctx.Err() != nil {
		return installedRefReply{}, dispatched
	}
	var envelope struct {
		Version int               `json:"version"`
		Output  installedRefReply `json:"output"`
		Error   string            `json:"error"`
	}
	if json.Unmarshal(output.frame(), &envelope) != nil || envelope.Version != 1 || envelope.Error != "" {
		return installedRefReply{}, true
	}
	reply := envelope.Output
	if reply.Outcome == "exited" && (reply.Code == nil || *reply.Code <= 0 ||
		reply.Stderr == nil || reply.Stdout == nil) {
		return installedRefReply{}, true
	}
	return reply, true
}
