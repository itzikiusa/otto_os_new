// Package history supplies the Git worker's authorized, read-only repository operations.
package history

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type request struct {
	Operation        string  `json:"operation"`
	Path             string  `json:"path"`
	File             *string `json:"file"`
	Base             *string `json:"base"`
	Rev              string  `json:"rev"`
	Limit            *uint32 `json:"limit"`
	Skip             uint32  `json:"skip"`
	All              bool    `json:"all"`
	Follow           bool    `json:"follow"`
	Grep             *string `json:"grep"`
	Author           *string `json:"author"`
	Until            *string `json:"until"`
	NativeGraph      bool    `json:"native_graph"`
	Target           *string `json:"target"`
	OldPath          *string `json:"old_path"`
	Summary          bool    `json:"summary"`
	Full             bool    `json:"full"`
	IgnoreWhitespace bool    `json:"ignore_whitespace"`
}

// Leave headroom inside the host's two-second deadline for cleanup and replies.
const workerDeadline = 1400 * time.Millisecond

func Handle(input json.RawMessage) (any, error) {
	ctx, cancel := context.WithTimeout(context.Background(), workerDeadline)
	defer cancel()
	return HandleContext(ctx, input)
}

func HandleContext(ctx context.Context, input json.RawMessage) (any, error) {
	var req request
	if err := json.Unmarshal(input, &req); err != nil {
		return nil, fmt.Errorf("decode Git history input: %w", err)
	}
	if !filepath.IsAbs(req.Path) {
		return nil, invalid("Git history requires an absolute repository path")
	}
	if info, err := os.Stat(req.Path); err != nil || !info.IsDir() {
		return nil, fmt.Errorf("repo path missing: %s", req.Path)
	}
	g := LocalGit{repoPath: req.Path}
	rev := strings.TrimSpace(req.Rev)
	if rev == "" {
		rev = "HEAD"
	}
	switch req.Operation {
	case "log", "file_history", "native_graph":
		limit := uint32(50)
		if req.Limit != nil {
			limit = *req.Limit
		}
		return g.Log(ctx, LogOptions{
			Limit: limit, Skip: req.Skip, All: req.All, Path: req.File,
			Follow: req.Follow || req.Operation == "file_history", Grep: req.Grep, Author: req.Author, Until: req.Until,
			NativeGraph: req.NativeGraph || req.Operation == "native_graph",
		})
	case "refs":
		return g.Refs(ctx, req.Base)
	case "blame":
		if req.File == nil {
			return nil, invalid("path must not be empty")
		}
		return g.Blame(ctx, *req.File, rev)
	case "file":
		if req.File == nil {
			return nil, invalid("path must not be empty")
		}
		return g.File(ctx, *req.File, rev)
	case "diff":
		target := DiffTarget{Kind: "worktree"}
		if req.Target != nil {
			var err error
			target, err = ParseDiffTarget(*req.Target)
			if err != nil {
				return nil, err
			}
		}
		caps := &DefaultDiffCaps
		if req.Full && req.File != nil && *req.File != "" {
			caps = &FullFileDiffCaps
		}
		return g.Diff(ctx, target, DiffOptions{Path: req.File, OldPath: req.OldPath, Summary: req.Summary, Caps: caps, IgnoreWhitespace: req.IgnoreWhitespace})
	default:
		return nil, fmt.Errorf("unknown Git operation %q", req.Operation)
	}
}
