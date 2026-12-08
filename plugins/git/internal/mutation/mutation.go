// Package mutation runs the separate Git write worker's host-authorized commands.
package mutation

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/itzikiusa/otto-plugin-git/internal/gitprocess"
)

const (
	mutationTimeout = 30 * time.Second
	diagnosticCap   = 64 << 10
)

type request struct {
	Operation  string   `json:"operation"`
	Path       string   `json:"path"`
	Paths      []string `json:"paths"`
	Unborn     bool     `json:"unborn"`
	SHA        string   `json:"sha"`
	Message    string   `json:"message"`
	Amend      bool     `json:"amend"`
	Sign       *bool    `json:"sign"`
	Hooks      string   `json:"hooks"`
	PatchHex   string   `json:"patch_hex"`
	Branch     string   `json:"branch"`
	Name       string   `json:"name"`
	From       string   `json:"from"`
	StartPoint string   `json:"start_point"`
	Track      bool     `json:"track"`
}

type command struct {
	args            []string
	stdin           string
	literalPathspec bool
	configuredHooks bool
	localOnly       bool
}

type result struct {
	Outcome    string  `json:"outcome"`
	Conflicted *bool   `json:"conflicted,omitempty"`
	SHA        string  `json:"sha,omitempty"`
	Code       *int    `json:"code,omitempty"`
	Stderr     *string `json:"stderr,omitempty"`
	Stdout     *string `json:"stdout,omitempty"`
}

// Handle serves only the operations allowed in mutation mode.
func Handle(payload json.RawMessage) (any, error) {
	var req request
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, fmt.Errorf("decode Git mutation input: %w", err)
	}
	if req.Operation == "capabilities" {
		return struct {
			Capabilities []string `json:"capabilities"`
		}{[]string{"stage", "unstage", "commit", "stage_hunk", "unstage_hunk", "discard_hunk", "create_branch", "rename_branch", "checkout", "stash_save", "stash_apply", "stash_pop_sha", "create_tag", "delete_tag", "create_annotated_tag"}}, nil
	}
	if !filepath.IsAbs(req.Path) {
		return nil, errors.New("Git mutation requires an absolute repository path")
	}
	if info, err := os.Stat(req.Path); err != nil || !info.IsDir() {
		return nil, errors.New("Git mutation repository path is missing")
	}
	cmd, err := mutationCommand(req)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), mutationTimeout)
	defer cancel()
	return runMutation(ctx, req, cmd), nil
}

func mutationCommand(req request) (command, error) {
	if req.Hooks != "" && req.Hooks != "disabled" && req.Hooks != "configured" {
		return command{}, errors.New("invalid Git mutation hook policy")
	}
	switch req.Operation {
	case "stage", "unstage":
		if len(req.Paths) == 0 {
			return command{}, fmt.Errorf("no paths to %s", req.Operation)
		}
		var input strings.Builder
		for _, path := range req.Paths {
			if path == "" || strings.ContainsAny(path, "\x00\n\r") {
				return command{}, errors.New("invalid Git mutation path")
			}
			input.WriteString(path)
			input.WriteByte(0)
		}
		args := []string{"add"}
		if req.Operation == "unstage" {
			args = []string{"restore", "--staged"}
			if req.Unborn {
				args = []string{"reset", "-q"}
			}
		}
		args = append(args, "--pathspec-from-file=-", "--pathspec-file-nul")
		return command{args: args, stdin: input.String(), literalPathspec: true}, nil
	case "commit":
		return commitCommand(req)
	case "stage_hunk", "unstage_hunk", "discard_hunk":
		return hunkCommand(req)
	case "create_branch", "rename_branch":
		return branchCommand(req)
	case "create_tag", "delete_tag", "create_annotated_tag":
		return tagCommand(req)
	case "stash_save", "stash_apply", "stash_pop_sha":
		return stashCommand(req)
	case "checkout":
		if !validRefArg(req.Branch) || req.Hooks == "configured" {
			return command{}, errors.New("invalid local checkout request")
		}
		// Even if the target disappears after host qualification, do not
		// create a tracking branch or interpret the argument as a path.
		return command{args: []string{"checkout", "--no-guess", "--no-recurse-submodules", "--end-of-options", req.Branch, "--"}, localOnly: true}, nil
	default:
		return command{}, fmt.Errorf("unknown Git mutation %q", req.Operation)
	}
}

func validRefArg(value string) bool {
	return value != "" && !strings.HasPrefix(value, "-") && !strings.ContainsAny(value, "\x00\r\n")
}

func tagCommand(req request) (command, error) {
	if !validRefArg(req.Name) || req.Sign != nil || req.Hooks == "configured" {
		return command{}, errors.New("invalid local Git tag request")
	}
	// A changed repo config must never launch a signer in preview.
	args := []string{"-c", "tag.gpgsign=false", "-c", "tag.forceSignAnnotated=false", "tag"}
	if req.Operation == "create_annotated_tag" {
		if req.Message == "" || strings.ContainsRune(req.Message, '\x00') {
			return command{}, errors.New("invalid Git tag annotation")
		}
		args = append(args, "-a", "-m", req.Message)
	} else if req.Message != "" {
		return command{}, errors.New("message is only valid for an annotated Git tag")
	}
	if req.Operation == "delete_tag" {
		if req.SHA != "" {
			return command{}, errors.New("invalid local Git tag deletion target")
		}
		args = append(args, "-d", "--end-of-options", req.Name)
	} else {
		if !fullOID(req.SHA) {
			return command{}, errors.New("Git tag creation needs a full object ID")
		}
		args = append(args, "--end-of-options", req.Name, req.SHA)
	}
	return command{args: args, localOnly: true}, nil
}

func fullOID(value string) bool {
	return (len(value) == 40 || len(value) == 64) && strings.Trim(value, "0123456789abcdefABCDEF") == ""
}

func branchCommand(req request) (command, error) {
	if !validRefArg(req.Name) {
		return command{}, errors.New("invalid Git branch name")
	}
	if req.Operation == "rename_branch" {
		if !validRefArg(req.From) {
			return command{}, errors.New("invalid Git branch source")
		}
		return command{args: []string{"branch", "-m", "--end-of-options", req.From, req.Name}, localOnly: true}, nil
	}
	args := []string{"branch"}
	if req.Track {
		if req.StartPoint != "origin/"+req.Name {
			return command{}, errors.New("invalid Git branch tracking source")
		}
		args = append(args, "--track")
	}
	args = append(args, "--end-of-options", req.Name)
	if req.StartPoint != "" {
		if !validRefArg(req.StartPoint) {
			return command{}, errors.New("invalid Git branch start point")
		}
		args = append(args, req.StartPoint)
	}
	return command{args: args, localOnly: true}, nil
}

func commitCommand(req request) (command, error) {
	if strings.ContainsRune(req.Message, '\x00') {
		return command{}, errors.New("invalid commit message")
	}
	args := []string{"commit"}
	if strings.TrimSpace(req.Message) == "" {
		if !req.Amend {
			return command{}, errors.New("empty commit message")
		}
		args = append(args, "--amend", "--no-edit")
	} else {
		args = append(args, "-m", req.Message)
		if req.Amend {
			args = append(args, "--amend")
		}
	}
	if req.Sign != nil {
		if *req.Sign {
			args = append(args, "-S")
		} else {
			args = append(args, "--no-gpg-sign")
		}
	}
	return command{args: args, configuredHooks: req.Hooks == "configured"}, nil
}

func hunkCommand(req request) (command, error) {
	patch, err := hex.DecodeString(req.PatchHex)
	if err != nil || len(patch) == 0 {
		return command{}, errors.New("invalid Git hunk patch bytes")
	}
	args := []string{"apply"}
	if req.Operation != "discard_hunk" {
		args = append(args, "--cached")
	}
	if req.Operation != "stage_hunk" {
		args = append(args, "--reverse")
	}
	args = append(args, "--recount", "--whitespace=nowarn", "-")
	return command{args: args, stdin: string(patch)}, nil
}

func runMutation(ctx context.Context, req request, cmd command) result {
	stdout, stderr, err := runGit(ctx, req.Path, cmd)
	if strings.HasPrefix(req.Operation, "stash_") {
		return stashResult(ctx, req.Operation, stdout, stderr, err)
	}
	for attempt := 1; attempt <= 2 && cmd.args[0] == "apply" && indexLockRefusal(err, stderr); attempt++ {
		// Git failed to acquire the index lock before applying the patch.
		// Retry this settled failure within the same request.
		select {
		case <-ctx.Done():
			return result{Outcome: "unknown"}
		case <-time.After(time.Duration(attempt) * 300 * time.Millisecond):
		}
		stdout, stderr, err = runGit(ctx, req.Path, cmd)
	}
	if err != nil {
		var exit *exec.ExitError
		if ctx.Err() != nil || !errors.As(err, &exit) || exit.ExitCode() < 0 {
			return result{Outcome: "unknown"}
		}
		code := exit.ExitCode()
		return result{Outcome: "exited", Code: &code, Stderr: &stderr, Stdout: &stdout}
	}
	if req.Operation != "commit" {
		return result{Outcome: "applied"}
	}
	head, _, err := runGit(ctx, req.Path, command{args: []string{"rev-parse", "HEAD"}})
	sha := strings.TrimSpace(head)
	if err != nil || !fullOID(sha) {
		return result{Outcome: "unknown"}
	}
	return result{Outcome: "applied", SHA: sha}
}

func indexLockRefusal(err error, stderr string) bool {
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() <= 0 {
		return false
	}
	line, _, _ := strings.Cut(stderr, "\n")
	return strings.HasPrefix(line, "fatal: Unable to create '") && strings.HasSuffix(line, "/index.lock': File exists.")
}

func runGit(ctx context.Context, repo string, c command) (string, string, error) {
	cmd := exec.CommandContext(ctx, "git", c.args...)
	cmd.Dir = repo
	config := "'core.fsmonitor=false' 'protocol.ext.allow=never'"
	if !c.configuredHooks {
		config += " 'core.hooksPath=" + os.DevNull + "'"
	}
	cmd.Env = append(cmd.Environ(), "GIT_CONFIG_PARAMETERS="+config,
		"GIT_TERMINAL_PROMPT=0", "GIT_PAGER=cat", "LC_ALL=C")
	if c.localOnly {
		// Local-only operations must stay offline if Git encounters a missing object
		// promised by a remote in a partial clone.
		cmd.Env = append(cmd.Env, "GIT_NO_LAZY_FETCH=1", "GIT_ALLOW_PROTOCOL=")
	}
	if c.literalPathspec {
		cmd.Env = append(cmd.Env, "GIT_LITERAL_PATHSPECS=1")
	}
	if c.stdin != "" {
		cmd.Stdin = strings.NewReader(c.stdin)
	}
	gitprocess.ConfigureCancellation(cmd)
	cmd.WaitDelay = time.Second
	var stdout, stderr diagnosticBuffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	return stdout.data.String(), stderr.data.String(), err
}

type diagnosticBuffer struct{ data bytes.Buffer }

func (b *diagnosticBuffer) Write(p []byte) (int, error) {
	// Drain oversized output without cancelling a potentially applied write.
	_, _ = b.data.Write(p[:min(diagnosticCap-b.data.Len(), len(p))])
	return len(p), nil
}
